package com.hqpush.biz.application.radar;

import com.hqpush.biz.application.StrategyRadarService;
import com.hqpush.biz.application.WebhookEndpointService;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.infrastructure.client.AiScreenerClient;
import com.hqpush.biz.infrastructure.persistence.StrategyRadarMapper;
import com.hqpush.biz.infrastructure.redis.RadarCooldownStore;
import com.hqpush.biz.infrastructure.redis.RateLimiter;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.stereotype.Service;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionException;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.TimeUnit;

/**
 * 策略雷达执行引擎：5 秒同条件选股结果进程内单飞去重、入池/离池差集计算、单次端点加载与日志重放。
 *
 * <p>多副本互斥改由 {@link StrategyRadarMapper#claimDueActive(int)} 数据库原子认领保证，
 * 取消单雷达 Redis 分布式锁热路径 RTT；{@code runNow} 与 {@code replayLog} 均受账号限流保护。</p>
 */
@Service
public class RadarExecutionService {

    private static final long SCREEN_CACHE_TTL_NS = TimeUnit.SECONDS.toNanos(5);
    private static final int MAX_SCREEN_CACHE_ENTRIES = 512;

    @FunctionalInterface
    public interface ScreenClient {
        List<Map<String, Object>> screen(String market, Map<String, Object> condition,
                                         Map<String, Object> filters, String sortBy, int limit);
    }

    public record RunOutcome(
            int hitCount,
            int enteredCount,
            int exitedCount,
            boolean pushed,
            boolean delivered,
            Integer statusCode,
            Long latencyMs,
            String errorMsg,
            List<Map<String, Object>> enteredSymbols
    ) {
    }

    private record ScreenCacheKey(String market, Map<String, Object> condition,
                                  Map<String, Object> filters, String sortBy, int limit) {
    }

    private record CachedScreen(long expiresAtNs, CompletableFuture<List<Map<String, Object>>> future) {
        boolean isValid(long nowNs) {
            return nowNs < expiresAtNs && !future.isCompletedExceptionally();
        }
    }

    private final StrategyRadarMapper mapper;
    private final StrategyRadarService radarService;
    private final WebhookEndpointService endpointService;
    private final ScreenClient screenClient;
    private final RadarCooldownStore cooldowns;
    private final RadarDispatcher dispatcher;
    private final RadarJson radarJson;
    private final RateLimiter rateLimiter;
    private final ConcurrentHashMap<ScreenCacheKey, CachedScreen> screenCache = new ConcurrentHashMap<>();

    @Autowired
    public RadarExecutionService(StrategyRadarMapper mapper,
                                 StrategyRadarService radarService,
                                 WebhookEndpointService endpointService,
                                 AiScreenerClient aiScreenerClient,
                                 RadarCooldownStore cooldowns,
                                 RadarDispatcher dispatcher,
                                 RadarJson radarJson,
                                 RateLimiter rateLimiter) {
        this(mapper, radarService, endpointService, aiScreenerClient::screen,
                cooldowns, dispatcher, radarJson, rateLimiter);
    }

    public RadarExecutionService(StrategyRadarMapper mapper,
                                 StrategyRadarService radarService,
                                 WebhookEndpointService endpointService,
                                 ScreenClient screenClient,
                                 RadarCooldownStore cooldowns,
                                 RadarDispatcher dispatcher,
                                 RadarJson radarJson,
                                 RateLimiter rateLimiter) {
        this.mapper = mapper;
        this.radarService = radarService;
        this.endpointService = endpointService;
        this.screenClient = screenClient;
        this.cooldowns = cooldowns;
        this.dispatcher = dispatcher;
        this.radarJson = radarJson;
        this.rateLimiter = rateLimiter;
    }

    /** 手动立即执行（限流 + 绕过冷却过滤、选股短缓存与静默/熔断门控）。 */
    public RunOutcome runNow(String userId, String radarId) {
        rateLimiter.checkAccountAction(userId);
        StrategyRadar radar = radarService.getOwned(userId, radarId);
        return evaluate(radar, true);
    }

    /** 投递日志重放（限流 + 严格校验绑定端点仍存在且处于启用态）。 */
    public Map<String, Object> replayLog(String userId, String radarId, String logId) {
        rateLimiter.checkAccountAction(userId);
        StrategyRadar radar = radarService.getOwned(userId, radarId);
        RadarTriggerLog old = mapper.findLogById(logId);
        if (old == null || !Objects.equals(old.getRadarId(), radarId) || !Objects.equals(old.getUserId(), userId)) {
            throw new NotFoundException("trigger log not found");
        }
        List<Map<String, Object>> syms = radarJson.parseMapList(old.getSymbolsJson());
        if (syms.isEmpty()) {
            throw new BadRequestException("log has empty symbols");
        }
        WebhookEndpoint ep = null;
        if (old.getEndpointId() != null && !old.getEndpointId().isBlank()) {
            try {
                ep = endpointService.getOwned(userId, old.getEndpointId());
            } catch (NotFoundException e) {
                throw new BadRequestException("endpoint disabled or deleted");
            }
            if (!ep.isEnabled()) {
                throw new BadRequestException("endpoint disabled or deleted");
            }
        }
        String eventType = (old.getEventType() == null || old.getEventType().isBlank())
                ? RadarCooldownStore.EVENT_ENTER : old.getEventType();
        RadarDispatcher.DeliveryResult res = dispatcher.dispatchOne(radar, syms, ep, old.getChannel(), eventType);
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("delivered", res.delivered());
        out.put("statusCode", res.statusCode());
        out.put("latencyMs", res.latencyMs());
        out.put("errorMsg", res.errorMsg());
        return out;
    }

    /** 执行单条雷达扫描（无每雷达分布式锁，定时调度使用 5s 同条件选股去重缓存）。 */
    public RunOutcome evaluate(StrategyRadar radar, boolean forceNotify) {
        Map<String, Object> cond = radarJson.parseMap(radar.getConditionJson());
        Map<String, Object> filters = radar.getFiltersJson() == null
                ? Map.of() : radarJson.parseMap(radar.getFiltersJson());
        List<Map<String, Object>> currentRows = forceNotify
                ? screenClient.screen(radar.getMarket(), cond, filters, radar.getSortBy(), 100)
                : screenCached(radar.getMarket(), cond, filters, radar.getSortBy(), 100);

        boolean firstBaseline = radar.getLastHitsJson() == null;
        Set<String> prevSet = radarJson.parseStringSet(radar.getLastHitsJson());
        List<String> currentSyms = new ArrayList<>();
        List<Map<String, Object>> entered = new ArrayList<>();
        List<String> enteredSyms = new ArrayList<>();
        for (Map<String, Object> row : currentRows) {
            String sym = String.valueOf(row.getOrDefault("symbol", ""));
            if (sym.isBlank()) {
                continue;
            }
            currentSyms.add(sym);
            if (!prevSet.contains(sym)) {
                entered.add(row);
                enteredSyms.add(sym);
            }
        }
        Set<String> currentSet = new LinkedHashSet<>(currentSyms);
        List<Map<String, Object>> exitedRows = new ArrayList<>();
        for (String oldSym : prevSet) {
            if (!currentSet.contains(oldSym)) {
                exitedRows.add(RadarJson.object("symbol", oldSym));
            }
        }

        if (firstBaseline && !forceNotify) {
            mapper.updateRunState(radar.getId(), currentSyms.size(), radarJson.toJson(currentSyms));
            return new RunOutcome(currentSyms.size(), 0, 0, false, false, null, null, null, List.of());
        }

        List<Map<String, Object>> toPushEnter = !entered.isEmpty()
                ? entered
                : (forceNotify && !currentRows.isEmpty() ? currentRows : List.of());
        if (!forceNotify) {
            toPushEnter = cooldowns.filter(radar, toPushEnter, RadarCooldownStore.EVENT_ENTER);
        }
        List<Map<String, Object>> toPushExit = forceNotify
                ? exitedRows
                : cooldowns.filter(radar, exitedRows, RadarCooldownStore.EVENT_EXIT);

        Summary summary = new Summary();
        RadarDispatcher.DispatchSummary enterDs = null;
        RadarDispatcher.DispatchSummary exitDs = null;
        if (!toPushEnter.isEmpty() || !toPushExit.isEmpty()) {
            RadarDispatcher.ResolvedEndpoints endpoints = dispatcher.resolveEndpoints(radar);
            if (!toPushEnter.isEmpty()) {
                enterDs = dispatcher.dispatchGroup(
                        radar, toPushEnter, RadarCooldownStore.EVENT_ENTER, forceNotify, endpoints);
                summary.merge(enterDs);
                if (enterDs.delivered()) {
                    cooldowns.mark(radar, toPushEnter, RadarCooldownStore.EVENT_ENTER);
                }
            }
            if (!toPushExit.isEmpty()) {
                exitDs = dispatcher.dispatchGroup(
                        radar, toPushExit, RadarCooldownStore.EVENT_EXIT, forceNotify, endpoints);
                summary.merge(exitDs);
                if (exitDs.delivered()) {
                    cooldowns.mark(radar, toPushExit, RadarCooldownStore.EVENT_EXIT);
                }
            }
        }

        persistNextHits(radar, prevSet, currentSyms, enteredSyms, summary, enterDs, exitDs);
        return new RunOutcome(currentSyms.size(), entered.size(), exitedRows.size(),
                summary.pushed, summary.delivered, summary.statusCode, summary.latencyMs,
                summary.errorMsg, entered);
    }

    private List<Map<String, Object>> screenCached(String market, Map<String, Object> cond,
                                                   Map<String, Object> filters, String sortBy, int limit) {
        ScreenCacheKey key = new ScreenCacheKey(market, cond, filters, sortBy, limit);
        long nowNs = System.nanoTime();
        CachedScreen existing = screenCache.get(key);
        if (existing != null && existing.isValid(nowNs)) {
            return joinScreen(existing.future());
        }
        if (screenCache.size() > MAX_SCREEN_CACHE_ENTRIES) {
            screenCache.entrySet().removeIf(e -> !e.getValue().isValid(nowNs));
            if (screenCache.size() > MAX_SCREEN_CACHE_ENTRIES) {
                screenCache.clear();
            }
        }
        CompletableFuture<List<Map<String, Object>>> created = new CompletableFuture<>();
        CachedScreen candidate = new CachedScreen(nowNs + SCREEN_CACHE_TTL_NS, created);
        CachedScreen winner = screenCache.compute(key, (k, cur) ->
                (cur != null && cur.isValid(nowNs)) ? cur : candidate);
        if (winner == candidate) {
            try {
                List<Map<String, Object>> rows = screenClient.screen(market, cond, filters, sortBy, limit);
                List<Map<String, Object>> safe = rows == null ? List.of() : List.copyOf(rows);
                created.complete(safe);
                return safe;
            } catch (Throwable t) {
                screenCache.remove(key, candidate);
                created.completeExceptionally(t);
                if (t instanceof RuntimeException re) {
                    throw re;
                }
                throw new IllegalStateException("radar screen failed", t);
            }
        }
        return joinScreen(winner.future());
    }

    private static List<Map<String, Object>> joinScreen(CompletableFuture<List<Map<String, Object>>> future) {
        try {
            return future.join();
        } catch (CompletionException ce) {
            if (ce.getCause() instanceof RuntimeException re) {
                throw re;
            }
            throw new IllegalStateException("radar screen failed", ce.getCause());
        }
    }

    private void persistNextHits(StrategyRadar radar, Set<String> prevSet, List<String> currentSyms,
                                 List<String> enteredSyms, Summary summary,
                                 RadarDispatcher.DispatchSummary enterDs,
                                 RadarDispatcher.DispatchSummary exitDs) {
        boolean enterFailed = enterDs != null && enterDs.pushed() && !enterDs.delivered();
        boolean exitFailed = exitDs != null && exitDs.pushed() && !exitDs.delivered();
        if (summary.pushed && !summary.delivered) {
            mapper.updateRunStateKeepHits(radar.getId(), currentSyms.size());
        } else if (exitFailed && !enterFailed) {
            LinkedHashSet<String> nextHits = new LinkedHashSet<>(prevSet);
            nextHits.addAll(enteredSyms);
            mapper.updateRunState(radar.getId(), currentSyms.size(), radarJson.toJson(nextHits));
        } else {
            Set<String> nextHits = new LinkedHashSet<>(currentSyms);
            if (enterFailed) {
                nextHits = new LinkedHashSet<>(prevSet);
                nextHits.retainAll(currentSyms);
            }
            if (exitFailed) {
                nextHits.addAll(prevSet);
            }
            mapper.updateRunState(radar.getId(), currentSyms.size(), radarJson.toJson(nextHits));
        }
    }

    private static final class Summary {
        boolean pushed;
        boolean delivered;
        Integer statusCode;
        Long latencyMs;
        String errorMsg;

        void merge(RadarDispatcher.DispatchSummary ds) {
            if (ds == null) {
                return;
            }
            pushed |= ds.pushed();
            delivered |= ds.delivered();
            if (ds.statusCode() != null) {
                statusCode = ds.statusCode();
            }
            if (ds.latencyMs() != null) {
                latencyMs = ds.latencyMs();
            }
            if (ds.errorMsg() != null) {
                errorMsg = ds.errorMsg();
            }
        }
    }
}
