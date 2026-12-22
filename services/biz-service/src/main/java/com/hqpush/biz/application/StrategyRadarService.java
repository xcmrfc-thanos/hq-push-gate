package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.radar.AiScreenerClient;
import com.hqpush.biz.application.radar.MarketCalendar;
import com.hqpush.biz.application.radar.RadarCooldownStore;
import com.hqpush.biz.application.radar.RadarDispatcher;
import com.hqpush.biz.application.radar.RadarJson;
import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.StrategyRadarMapper;
import com.hqpush.biz.domain.WebhookEndpoint;
import jakarta.annotation.PreDestroy;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.time.Duration;
import java.time.ZonedDateTime;
import java.util.*;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.regex.Pattern;

/**
 * 策略雷达（动态选股池 Hook）Application Facade。
 *
 * <p>核心引擎已拆分为 {@code application/radar} 下的单一职责组件：
 * {@link MarketCalendar} 交易时段、{@link RadarCooldownStore} 冷却批查写、
 * {@link AiScreenerClient} AI 选股客户端、{@link RadarDispatcher} 多端点派发与日志落库。</p>
 */
@Service
public class StrategyRadarService {

    private static final Logger log = LoggerFactory.getLogger(StrategyRadarService.class);
    private static final ObjectMapper OM = new ObjectMapper();
    private static final int MAX_RADARS_PER_USER = 20;
    private static final Set<String> ALLOWED_CHANNELS = Set.of("webhook", "feishu", "dd", "wecom", "email");
    private static final Set<String> ALLOWED_MARKETS = Set.of("A_SHARE", "HK", "US", "CRYPTO");
    private static final Pattern UUID_PATTERN = Pattern.compile(
            "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$");
    private static final String EVENT_ENTER = RadarCooldownStore.enterEvent();
    private static final String EVENT_EXIT = RadarCooldownStore.exitEvent();

    @FunctionalInterface
    public interface ScreenClient {
        List<Map<String, Object>> screen(String market, Map<String, Object> condition,
                                         Map<String, Object> filters, String sortBy, int limit);
    }

    @FunctionalInterface
    public interface HookPusher extends RadarDispatcher.HookPusher {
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

    private final StrategyRadarMapper mapper;
    private final WebhookEndpointService endpointService;
    private final ScreenClient screenClient;
    private final boolean schedulerEnabled;
    private final RedisSchedulerLock schedulerLock;
    private final RadarCooldownStore cooldowns;
    private final RadarDispatcher dispatcher;
    private final ExecutorService radarPool = Executors.newFixedThreadPool(4, r -> {
        Thread t = new Thread(r, "radar-eval");
        t.setDaemon(true);
        return t;
    });

    @Autowired
    public StrategyRadarService(StrategyRadarMapper mapper,
                                WebhookEndpointService endpointService,
                                AlertProxyService alertProxy,
                                RedisSchedulerLock schedulerLock,
                                StringRedisTemplate redis,
                                @Value("${hq.ai.url:http://127.0.0.1:23041}") String aiUrl,
                                @Value("${hq.radar.enabled:true}") boolean schedulerEnabled) {
        this(mapper, endpointService, defaultScreenClient(aiUrl), alertProxy::pushRadarHook,
                schedulerEnabled, schedulerLock, redis);
    }

    StrategyRadarService(StrategyRadarMapper mapper, WebhookEndpointService endpointService,
                         ScreenClient screenClient, HookPusher hookPusher, boolean schedulerEnabled) {
        this(mapper, endpointService, screenClient, hookPusher, schedulerEnabled, null, null);
    }

    StrategyRadarService(StrategyRadarMapper mapper, WebhookEndpointService endpointService,
                         ScreenClient screenClient, HookPusher hookPusher, boolean schedulerEnabled,
                         RedisSchedulerLock schedulerLock) {
        this(mapper, endpointService, screenClient, hookPusher, schedulerEnabled, schedulerLock, null);
    }

    StrategyRadarService(StrategyRadarMapper mapper, WebhookEndpointService endpointService,
                         ScreenClient screenClient, HookPusher hookPusher, boolean schedulerEnabled,
                         RedisSchedulerLock schedulerLock, StringRedisTemplate redis) {
        this.mapper = mapper;
        this.endpointService = endpointService;
        this.screenClient = screenClient;
        this.schedulerEnabled = schedulerEnabled;
        this.schedulerLock = schedulerLock;
        this.cooldowns = new RadarCooldownStore(mapper, redis);
        this.dispatcher = new RadarDispatcher(mapper, endpointService, hookPusher);
    }

    private static ScreenClient defaultScreenClient(String aiUrl) {
        AiScreenerClient client = new AiScreenerClient(aiUrl);
        return client::screen;
    }

    public List<StrategyRadar> list(String userId) {
        return mapper.listByUser(userId);
    }

    public StrategyRadar getOwned(String userId, String id) {
        StrategyRadar r = mapper.findById(id);
        if (r == null || !Objects.equals(r.getUserId(), userId)) {
            throw new RuleService.NotFoundException("radar not found");
        }
        return r;
    }

    @Transactional
    public StrategyRadar create(String userId, String name, String market, String conditionJson,
                                String filtersJson, String sortBy, Integer intervalSec,
                                String channelPrefer, List<String> endpointIds,
                                boolean tradingHoursOnly, Integer cooldownSec) {
        if (name == null || name.isBlank() || name.trim().length() > 64) {
            throw new RuleService.BadRequestException("radar name required (1..64 chars)");
        }
        String mkt = (market == null || market.isBlank()) ? "A_SHARE" : market.trim().toUpperCase(Locale.ROOT);
        if (!ALLOWED_MARKETS.contains(mkt)) {
            throw new RuleService.BadRequestException("unsupported market: " + mkt);
        }
        validateJsonObject(conditionJson, "condition");
        if (filtersJson != null && !filtersJson.isBlank()) {
            validateJsonObject(filtersJson, "filters");
        }
        String ch = (channelPrefer == null || channelPrefer.isBlank())
                ? "webhook" : channelPrefer.trim().toLowerCase(Locale.ROOT);
        if (!ALLOWED_CHANNELS.contains(ch)) {
            throw new RuleService.BadRequestException("unsupported channel: " + ch);
        }
        int interval = intervalSec == null ? 60 : Math.min(Math.max(intervalSec, 30), 3600);
        int cooldown = cooldownSec == null ? 300 : Math.min(Math.max(cooldownSec, 30), 86400);
        List<String> eps = normalizeEndpointIds(endpointIds);
        validateOwnedEndpoints(userId, eps);

        mapper.lockUser(userId); // 串行化同用户创建，防并发绕过 20 条上限
        if (mapper.countByUser(userId) >= MAX_RADARS_PER_USER) {
            throw new RuleService.QuotaExceededException("最多创建 " + MAX_RADARS_PER_USER + " 个策略雷达");
        }

        StrategyRadar r = new StrategyRadar();
        r.setUserId(userId);
        r.setName(name.trim());
        r.setMarket(mkt);
        r.setConditionJson(conditionJson);
        r.setFiltersJson((filtersJson == null || filtersJson.isBlank()) ? null : filtersJson);
        r.setSortBy((sortBy == null || sortBy.isBlank()) ? "pct_desc" : sortBy.trim());
        r.setIntervalSec(interval);
        r.setChannelPrefer(ch);
        r.setEndpointIdsJson(eps.isEmpty() ? null : RadarJson.toJson(eps));
        r.setTradingHoursOnly(tradingHoursOnly ? 1 : 0);
        r.setCooldownSec(cooldown);
        r.setStatus(1);
        mapper.insert(r);
        return r;
    }

    /** 编辑策略雷达（PUT /api/v1/radars/{id}）：未传字段沿用原值，校验规则与 create 一致。 */
    @Transactional
    public StrategyRadar update(String userId, String id, String name, String market, String conditionJson,
                                String filtersJson, String sortBy, Integer intervalSec,
                                String channelPrefer, List<String> endpointIds,
                                Boolean tradingHoursOnly, Integer cooldownSec) {
        StrategyRadar r = getOwned(userId, id);
        String nextName = name == null ? r.getName() : name;
        if (nextName == null || nextName.isBlank() || nextName.trim().length() > 64) {
            throw new RuleService.BadRequestException("radar name required (1..64 chars)");
        }
        String mkt = (market == null || market.isBlank())
                ? r.getMarket() : market.trim().toUpperCase(Locale.ROOT);
        if (!ALLOWED_MARKETS.contains(mkt)) {
            throw new RuleService.BadRequestException("unsupported market: " + mkt);
        }
        String cond = conditionJson == null ? r.getConditionJson() : conditionJson;
        validateJsonObject(cond, "condition");
        String filters = filtersJson == null ? r.getFiltersJson()
                : (filtersJson.isBlank() ? null : filtersJson);
        if (filters != null && !filters.isBlank()) {
            validateJsonObject(filters, "filters");
        }
        String ch = (channelPrefer == null || channelPrefer.isBlank())
                ? r.getChannelPrefer() : channelPrefer.trim().toLowerCase(Locale.ROOT);
        if (!ALLOWED_CHANNELS.contains(ch)) {
            throw new RuleService.BadRequestException("unsupported channel: " + ch);
        }
        int interval = intervalSec == null ? r.getIntervalSec()
                : Math.min(Math.max(intervalSec, 30), 3600);
        int cooldown = cooldownSec == null ? r.getCooldownSec()
                : Math.min(Math.max(cooldownSec, 30), 86400);
        List<String> eps = endpointIds == null
                ? RadarJson.parseStringList(r.getEndpointIdsJson())
                : normalizeEndpointIds(endpointIds);
        validateOwnedEndpoints(userId, eps);

        r.setName(nextName.trim());
        r.setMarket(mkt);
        r.setConditionJson(cond);
        r.setFiltersJson(filters);
        r.setSortBy((sortBy == null || sortBy.isBlank()) ? r.getSortBy() : sortBy.trim());
        r.setIntervalSec(interval);
        r.setChannelPrefer(ch);
        r.setEndpointIdsJson(eps.isEmpty() ? null : RadarJson.toJson(eps));
        if (tradingHoursOnly != null) {
            r.setTradingHoursOnly(tradingHoursOnly ? 1 : 0);
        }
        r.setCooldownSec(cooldown);
        mapper.update(r);
        return r;
    }

    public StrategyRadar updateStatus(String userId, String id, int status) {
        StrategyRadar r = getOwned(userId, id);
        int next = status == 1 ? 1 : 0;
        mapper.updateStatus(id, userId, next);
        r.setStatus(next);
        return r;
    }

    public void delete(String userId, String id) {
        getOwned(userId, id);
        mapper.delete(id, userId);
    }

    public List<RadarTriggerLog> listLogs(String userId, String radarId) {
        return listLogs(userId, radarId, 50, 0);
    }

    public List<RadarTriggerLog> listLogs(String userId, String radarId, Integer limit, Integer offset) {
        getOwned(userId, radarId);
        int safeLimit = limit == null ? 50 : Math.min(Math.max(limit, 1), 200);
        int safeOffset = offset == null ? 0 : Math.max(offset, 0);
        return mapper.listLogs(radarId, safeLimit, safeOffset);
    }

    public RunOutcome runNow(String userId, String radarId) {
        StrategyRadar r = getOwned(userId, radarId);
        return evaluate(r, true);
    }

    /** 投递日志一键重放（docs/14 P3-3）：复发历史 symbols_json 到原端点或默认渠道并追加新日志。 */
    public Map<String, Object> replayLog(String userId, String radarId, String logId) {
        StrategyRadar radar = getOwned(userId, radarId);
        RadarTriggerLog old = mapper.findLogById(logId);
        if (old == null || !Objects.equals(old.getRadarId(), radarId) || !Objects.equals(old.getUserId(), userId)) {
            throw new RuleService.NotFoundException("trigger log not found");
        }
        List<Map<String, Object>> syms = RadarJson.parseMapList(old.getSymbolsJson());
        if (syms.isEmpty()) {
            throw new RuleService.BadRequestException("log has empty symbols");
        }
        WebhookEndpoint ep = null;
        if (old.getEndpointId() != null && endpointService != null) {
            try {
                ep = endpointService.getOwned(userId, old.getEndpointId());
            } catch (Exception ignored) {
                ep = null;
            }
        }
        RadarDispatcher.DeliveryResult res = dispatcher.dispatchOne(radar, syms, ep, old.getChannel(),
                old.getEventType() == null || old.getEventType().isBlank() ? EVENT_ENTER : old.getEventType());
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("delivered", res.delivered());
        out.put("statusCode", res.statusCode());
        out.put("latencyMs", res.latencyMs());
        out.put("errorMsg", res.errorMsg());
        return out;
    }

    /** 扫描单条雷达：按单雷达细粒度锁串行，执行选股 → 差集 → 冷却过滤 → 多端点/通道推送 → 写日志与状态。 */
    public RunOutcome evaluate(StrategyRadar radar, boolean forceNotify) {
        String lockKey = "lock:radar:" + radar.getId();
        boolean locked = false;
        if (schedulerLock != null) {
            try {
                if (!schedulerLock.tryAcquire(lockKey, Duration.ofSeconds(Math.max(30, radar.getIntervalSec())))) {
                    log.info("radar {} already running on another instance, skip", radar.getId());
                    return new RunOutcome(radar.getLastHitCount(), 0, 0, false, false,
                            null, null, "radar lock busy", List.of());
                }
                locked = true;
            } catch (Exception e) {
                log.warn("acquire radar lock failed radar={}: {}", radar.getId(), e.getMessage());
                return new RunOutcome(radar.getLastHitCount(), 0, 0, false, false,
                        null, null, "radar lock unavailable", List.of());
            }
        }
        try {
            return evaluateLocked(radar, forceNotify);
        } finally {
            if (locked) {
                schedulerLock.release(lockKey);
            }
        }
    }

    private RunOutcome evaluateLocked(StrategyRadar radar, boolean forceNotify) {
        Map<String, Object> cond = RadarJson.parseMap(radar.getConditionJson());
        Map<String, Object> filters = radar.getFiltersJson() == null
                ? Map.of() : RadarJson.parseMap(radar.getFiltersJson());
        List<Map<String, Object>> currentRows = screenClient.screen(
                radar.getMarket(), cond, filters, radar.getSortBy(), 100);

        boolean firstBaseline = radar.getLastHitsJson() == null;
        Set<String> prevSet = RadarJson.parseStringSet(radar.getLastHitsJson());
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
        int exitedCount = 0;
        for (String oldSym : prevSet) {
            if (!currentSet.contains(oldSym)) {
                exitedCount++;
                exitedRows.add(RadarJson.object("symbol", oldSym));
            }
        }

        // 首次扫描仅建立基线，不立即全量推送 100 只标的（手动 runNow 立即测试推送除外）。
        if (firstBaseline && !forceNotify) {
            mapper.updateRunState(radar.getId(), currentSyms.size(), RadarJson.toJson(currentSyms));
            return new RunOutcome(currentSyms.size(), 0, 0, false, false,
                    null, null, null, List.of());
        }

        List<Map<String, Object>> toPushEnter = !entered.isEmpty()
                ? entered
                : (forceNotify && !currentRows.isEmpty() ? currentRows : List.of());
        toPushEnter = cooldowns.filter(radar, toPushEnter, EVENT_ENTER);
        List<Map<String, Object>> toPushExit = cooldowns.filter(radar, exitedRows, EVENT_EXIT);

        Summary summary = new Summary();
        RadarDispatcher.DispatchSummary enterDs = null;
        RadarDispatcher.DispatchSummary exitDs = null;
        if (!toPushEnter.isEmpty()) {
            enterDs = dispatcher.dispatchGroup(radar, toPushEnter, EVENT_ENTER, forceNotify);
            summary.merge(enterDs);
            if (enterDs.delivered()) {
                cooldowns.mark(radar, toPushEnter, EVENT_ENTER);
            }
        }
        if (!toPushExit.isEmpty()) {
            exitDs = dispatcher.dispatchGroup(radar, toPushExit, EVENT_EXIT, forceNotify);
            summary.merge(exitDs);
            if (exitDs.delivered()) {
                cooldowns.mark(radar, toPushExit, EVENT_EXIT);
            }
        }

        boolean enterPushed = enterDs != null && enterDs.pushed();
        boolean enterDelivered = enterDs != null && enterDs.delivered();
        boolean exitPushed = exitDs != null && exitDs.pushed();
        boolean exitDelivered = exitDs != null && exitDs.delivered();

        if (summary.pushed && !summary.delivered) {
            // 全部派发失败：保留旧 last_hits_json，下一轮仍按新入池/离池重试，避免漏推。
            mapper.updateRunStateKeepHits(radar.getId(), currentSyms.size());
        } else if (exitPushed && !exitDelivered && !(enterPushed && !enterDelivered)) {
            // 入池成功但离池全部失败：只推进已送达入池集，保留未送达离池标的供下一轮重试。
            LinkedHashSet<String> nextHits = new LinkedHashSet<>(prevSet);
            nextHits.addAll(enteredSyms);
            mapper.updateRunState(radar.getId(), currentSyms.size(), RadarJson.toJson(nextHits));
        } else {
            Set<String> nextHits = new LinkedHashSet<>(currentSyms);
            if (enterPushed && !enterDelivered) {
                nextHits = new LinkedHashSet<>(prevSet);
                nextHits.retainAll(currentSyms);
            }
            if (exitPushed && !exitDelivered) {
                nextHits.addAll(prevSet);
            }
            mapper.updateRunState(radar.getId(), currentSyms.size(), RadarJson.toJson(nextHits));
        }
        return new RunOutcome(currentSyms.size(), entered.size(), exitedCount,
                summary.pushed, summary.delivered, summary.statusCode, summary.latencyMs,
                summary.errorMsg, entered);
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

    private void validateOwnedEndpoints(String userId, List<String> eps) {
        if (!eps.isEmpty() && endpointService != null) {
            List<WebhookEndpoint> owned = endpointService.resolveOwnedEnabled(userId, eps);
            if (owned == null || owned.size() != eps.size()) {
                throw new RuleService.BadRequestException("endpointIds contains endpoint not owned or disabled");
            }
        }
    }

    private static List<String> normalizeEndpointIds(List<String> endpointIds) {
        if (endpointIds == null) {
            return List.of();
        }
        List<String> eps = endpointIds.stream()
                .filter(id -> id != null && !id.isBlank())
                .map(String::trim).distinct().toList();
        for (String id : eps) {
            if (!UUID_PATTERN.matcher(id).matches()) {
                throw new RuleService.BadRequestException("endpointIds must be valid UUIDs");
            }
        }
        return eps;
    }

    /** A 股交易时段门控（兼容旧调用；等价 MarketCalendar.isTradingHours("A_SHARE", now)）。 */
    static boolean isChinaTradingHours(ZonedDateTime cstNow) {
        return MarketCalendar.isChinaTradingHours(cstNow);
    }

    static boolean isTradingHours(String market) {
        return MarketCalendar.isTradingHours(market);
    }

    /** 多市场交易时段门控：A_SHARE/HK/US 按交易所本地时区，CRYPTO 7×24。 */
    static boolean isTradingHours(String market, ZonedDateTime now) {
        return MarketCalendar.isTradingHours(market, now);
    }

    @Scheduled(fixedDelayString = "${hq.radar.poll-ms:30000}")
    public void pollDueRadars() {
        if (!schedulerEnabled) {
            return;
        }
        List<StrategyRadar> active;
        try {
            active = mapper.listDueActive(200);
        } catch (Exception e) {
            log.debug("listDueActive radars skipped (table may not be migrated yet): {}", e.getMessage());
            return;
        }
        List<CompletableFuture<Void>> tasks = new ArrayList<>();
        for (StrategyRadar r : active) {
            if (r.getTradingHoursOnly() == 1 && !MarketCalendar.isTradingHours(r.getMarket())) {
                continue;
            }
            // 每个雷达使用独立细粒度锁（evaluate 内获取/释放），一个慢任务不阻塞整批。
            tasks.add(CompletableFuture.runAsync(() -> {
                try {
                    evaluate(r, false);
                } catch (Exception e) {
                    log.warn("evaluate radar {} failed: {}", r.getId(), e.getMessage());
                }
            }, radarPool));
        }
        if (!tasks.isEmpty()) {
            try {
                CompletableFuture.allOf(tasks.toArray(new CompletableFuture[0])).get(45, TimeUnit.SECONDS);
            } catch (TimeoutException te) {
                // 仅取消 Future，不提前释放仍在执行任务的雷达锁（由 evaluate finally 自行释放）。
                for (CompletableFuture<Void> task : tasks) {
                    task.cancel(true);
                }
                log.warn("radar poll batch wait timed out, cancelled {} pending futures", tasks.size());
            } catch (Exception e) {
                log.warn("radar poll batch wait ended: {}", e.getMessage());
            }
        }
    }

    @PreDestroy
    public void shutdown() {
        radarPool.shutdown();
        try {
            if (!radarPool.awaitTermination(10, TimeUnit.SECONDS)) {
                radarPool.shutdownNow();
            }
        } catch (InterruptedException e) {
            radarPool.shutdownNow();
            Thread.currentThread().interrupt();
        }
    }

    private static void validateJsonObject(String raw, String field) {
        if (raw == null || raw.isBlank()) {
            throw new RuleService.BadRequestException(field + " required");
        }
        try {
            JsonNode n = OM.readTree(raw);
            if (n == null || !n.isObject()) {
                throw new RuleService.BadRequestException(field + " must be a JSON object");
            }
        } catch (RuleService.BadRequestException e) {
            throw e;
        } catch (Exception e) {
            throw new RuleService.BadRequestException(field + " is not valid JSON");
        }
    }
}
