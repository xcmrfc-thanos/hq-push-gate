package com.hqpush.biz.application;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.StrategyRadarMapper;
import com.hqpush.biz.domain.WebhookEndpoint;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.http.client.SimpleClientHttpRequestFactory;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Service;
import org.springframework.web.client.RestClient;

import java.time.*;
import java.util.*;
import java.util.concurrent.*;

/**
 * 策略雷达（动态选股池 Hook）用例与定时扫描引擎（docs/14 P2-3 / P3-1 / P3-2 / P3-3）。
 *
 * 机制：
 * 1. 用户将任意 AI 选股条件（含日频技术指标与静态/基本面过滤器）保存为策略雷达；
 * 2. 支持绑定多个自定义 WebhookEndpoint（webhook/feishu/dd/wecom + 变量模板）或回落 channel_prefer；
 * 3. 支持交易时段门控（trading_hours_only：周一至周五 CST 09:25~11:35 / 12:55~15:05）；
 * 4. 扫描结果与上次命中集做差集，仅首次入池触发推送并写 radar_trigger_log，支持单条日志一键重放。
 */
@Service
public class StrategyRadarService {

    private static final Logger log = LoggerFactory.getLogger(StrategyRadarService.class);
    private static final int MAX_RADARS_PER_USER = 20;
    private static final Set<String> ALLOWED_CHANNELS = Set.of("webhook", "feishu", "dd", "wecom", "email");
    private static final Set<String> ALLOWED_MARKETS = Set.of("A_SHARE", "HK", "US", "CRYPTO");
    private static final ZoneId CST = ZoneId.of("Asia/Shanghai");
    private static final ObjectMapper OM = new ObjectMapper();

    @FunctionalInterface
    public interface ScreenClient {
        List<Map<String, Object>> screen(String market, Map<String, Object> condition,
                                         Map<String, Object> filters, String sortBy, int limit);
    }

    @FunctionalInterface
    public interface HookPusher {
        Map<String, Object> push(Map<String, Object> payload);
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
    private final HookPusher hookPusher;
    private final boolean schedulerEnabled;
    private final RedisSchedulerLock schedulerLock;
    private final StringRedisTemplate redis;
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
        this(mapper, endpointService, defaultScreenClient(aiUrl), alertProxy::pushRadarHook, schedulerEnabled, schedulerLock, redis);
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
        this.hookPusher = hookPusher;
        this.schedulerEnabled = schedulerEnabled;
        this.schedulerLock = schedulerLock;
        this.redis = redis;
    }

    private static ScreenClient defaultScreenClient(String aiUrl) {
        SimpleClientHttpRequestFactory rf = new SimpleClientHttpRequestFactory();
        rf.setConnectTimeout(3_000);
        rf.setReadTimeout(10_000);
        RestClient client = RestClient.builder().requestFactory(rf).baseUrl(aiUrl).build();
        return (market, condition, filters, sortBy, limit) -> {
            Map<String, Object> req = new LinkedHashMap<>();
            req.put("condition", condition);
            req.put("market", market);
            req.put("sort_by", sortBy);
            req.put("limit", limit);
            if (filters != null && !filters.isEmpty()) {
                req.put("filters", filters);
            }
            @SuppressWarnings("unchecked")
            Map<String, Object> resp = client.post()
                    .uri("/api/v1/ai/screen")
                    .header("Content-Type", "application/json")
                    .body(req)
                    .retrieve()
                    .body(Map.class);
            if (resp == null || !Integer.valueOf(0).equals(resp.get("code"))) {
                throw new IllegalStateException("ai-query screen failed: " + resp);
            }
            @SuppressWarnings("unchecked")
            Map<String, Object> data = (Map<String, Object>) resp.get("data");
            if (data == null) {
                return List.of();
            }
            @SuppressWarnings("unchecked")
            List<Map<String, Object>> syms = (List<Map<String, Object>>) data.get("symbols");
            return syms == null ? List.of() : syms;
        };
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

    public StrategyRadar create(String userId, String name, String market, String conditionJson,
                                String filtersJson, String sortBy, Integer intervalSec,
                                String channelPrefer, List<String> endpointIds,
                                boolean tradingHoursOnly, Integer cooldownSec) {
        if (name == null || name.isBlank() || name.trim().length() > 64) {
            throw new RuleService.BadRequestException("radar name required (1..64 chars)");
        }
        if (mapper.countByUser(userId) >= MAX_RADARS_PER_USER) {
            throw new RuleService.QuotaExceededException("最多创建 " + MAX_RADARS_PER_USER + " 个策略雷达");
        }
        String mkt = (market == null || market.isBlank()) ? "A_SHARE" : market.trim().toUpperCase();
        if (!ALLOWED_MARKETS.contains(mkt)) {
            throw new RuleService.BadRequestException("unsupported market: " + mkt);
        }
        validateJsonObject(conditionJson, "condition");
        if (filtersJson != null && !filtersJson.isBlank()) {
            validateJsonObject(filtersJson, "filters");
        }
        String ch = (channelPrefer == null || channelPrefer.isBlank())
                ? "webhook" : channelPrefer.trim().toLowerCase();
        if (!ALLOWED_CHANNELS.contains(ch)) {
            throw new RuleService.BadRequestException("unsupported channel: " + ch);
        }
        int interval = intervalSec == null ? 60 : Math.min(Math.max(intervalSec, 30), 3600);
        int cooldown = cooldownSec == null ? 300 : Math.min(Math.max(cooldownSec, 30), 86400);
        List<String> eps = endpointIds == null ? List.of() : endpointIds.stream()
                .filter(id -> id != null && !id.isBlank()).map(String::trim).distinct().toList();
        if (!eps.isEmpty() && endpointService != null) {
            List<WebhookEndpoint> owned = endpointService.resolveOwnedEnabled(userId, eps);
            if (owned.size() != eps.size()) {
                throw new RuleService.BadRequestException("endpointIds contains endpoint not owned or disabled");
            }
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
        r.setEndpointIdsJson(eps.isEmpty() ? null : toJson(eps));
        r.setTradingHoursOnly(tradingHoursOnly ? 1 : 0);
        r.setCooldownSec(cooldown);
        r.setStatus(1);
        mapper.insert(r);
        return r;
    }

    public StrategyRadar updateStatus(String userId, String id, int status) {
        StrategyRadar r = getOwned(userId, id);
        int next = status == 1 ? 1 : 0;
        mapper.updateStatus(id, next);
        r.setStatus(next);
        return r;
    }

    public void delete(String userId, String id) {
        getOwned(userId, id);
        mapper.delete(id);
    }

    public List<RadarTriggerLog> listLogs(String userId, String radarId) {
        getOwned(userId, radarId);
        return mapper.listLogs(radarId);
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
        List<Map<String, Object>> syms = parseMapList(old.getSymbolsJson());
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
        DeliveryResult res = dispatchOne(radar, syms, ep, old.getChannel(),
                old.getEventType() == null || old.getEventType().isBlank() ? "radar_enter" : old.getEventType());
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("delivered", res.delivered);
        out.put("statusCode", res.statusCode);
        out.put("latencyMs", res.latencyMs);
        out.put("errorMsg", res.errorMsg);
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
        Map<String, Object> cond = parseMap(radar.getConditionJson());
        Map<String, Object> filters = radar.getFiltersJson() == null ? Map.of() : parseMap(radar.getFiltersJson());
        List<Map<String, Object>> currentRows = screenClient.screen(
                radar.getMarket(), cond, filters, radar.getSortBy(), 100);

        boolean firstBaseline = radar.getLastHitsJson() == null;
        Set<String> prevSet = parseStringSet(radar.getLastHitsJson());
        List<String> currentSyms = new ArrayList<>();
        List<Map<String, Object>> entered = new ArrayList<>();
        for (Map<String, Object> row : currentRows) {
            String sym = String.valueOf(row.getOrDefault("symbol", ""));
            if (sym.isBlank()) {
                continue;
            }
            currentSyms.add(sym);
            if (!prevSet.contains(sym)) {
                entered.add(row);
            }
        }
        Set<String> currentSet = new LinkedHashSet<>(currentSyms);
        List<Map<String, Object>> exitedRows = new ArrayList<>();
        int exitedCount = 0;
        for (String oldSym : prevSet) {
            if (!currentSet.contains(oldSym)) {
                exitedCount++;
                Map<String, Object> item = new LinkedHashMap<>();
                item.put("symbol", oldSym);
                exitedRows.add(item);
            }
        }

        // 首次扫描仅建立基线，不立即全量推送 100 只标的（手动 runNow 立即测试推送除外）。
        if (firstBaseline && !forceNotify) {
            mapper.updateRunState(radar.getId(), currentSyms.size(), toJson(currentSyms));
            return new RunOutcome(currentSyms.size(), 0, 0, false, false,
                    null, null, null, List.of());
        }

        List<Map<String, Object>> toPushEnter = !entered.isEmpty()
                ? entered
                : (forceNotify && !currentRows.isEmpty() ? currentRows : List.of());
        toPushEnter = filterByCooldown(radar, toPushEnter);

        Summary summary = new Summary();
        if (!toPushEnter.isEmpty()) {
            markCooldown(radar, toPushEnter);
            deliverGroup(radar, toPushEnter, "radar_enter", forceNotify, summary);
        }
        if (!exitedRows.isEmpty()) {
            deliverGroup(radar, exitedRows, "radar_exit", forceNotify, summary);
        }

        mapper.updateRunState(radar.getId(), currentSyms.size(), toJson(currentSyms));
        return new RunOutcome(currentSyms.size(), entered.size(), exitedCount,
                summary.pushed, summary.delivered, summary.statusCode, summary.latencyMs, summary.errorMsg, entered);
    }

    private static final class Summary {
        boolean pushed;
        boolean delivered;
        Integer statusCode;
        Long latencyMs;
        String errorMsg;
    }

    private void deliverGroup(StrategyRadar radar, List<Map<String, Object>> symbols, String eventType,
                              boolean forceNotify, Summary summary) {
        List<WebhookEndpoint> targets = resolveEndpoints(radar);
        boolean explicitBound = parseStringList(radar.getEndpointIdsJson()).size() > 0;
        if (explicitBound && targets.isEmpty()) {
            summary.pushed = true;
            summary.errorMsg = "bound endpoints disabled or deleted";
            log.warn("radar {} explicit bound endpoints disabled or deleted (count={})",
                    radar.getId(), parseStringList(radar.getEndpointIdsJson()).size());
            RadarTriggerLog entry = new RadarTriggerLog();
            entry.setRadarId(radar.getId());
            entry.setUserId(radar.getUserId());
            entry.setEventType(eventType);
            entry.setSymbolsJson(toJson(symbols));
            entry.setHitCount(symbols.size());
            entry.setChannel(radar.getChannelPrefer());
            entry.setDelivered(0);
            entry.setErrorMsg(summary.errorMsg);
            mapper.insertLog(entry);
            return;
        }
        if (!targets.isEmpty()) {
            for (WebhookEndpoint ep : targets) {
                if (!forceNotify && ep.getTradingHoursOnly() == 1 && !isTradingHours(radar.getMarket())) {
                    continue;
                }
                summary.pushed = true;
                DeliveryResult dr = dispatchOne(radar, symbols, ep, ep.getEndpointType(), eventType);
                if (dr.delivered) {
                    summary.delivered = true;
                } else {
                    summary.errorMsg = dr.errorMsg;
                }
                summary.statusCode = dr.statusCode;
                summary.latencyMs = dr.latencyMs;
            }
        } else {
            summary.pushed = true;
            DeliveryResult dr = dispatchOne(radar, symbols, null, radar.getChannelPrefer(), eventType);
            summary.delivered = dr.delivered;
            summary.statusCode = dr.statusCode;
            summary.latencyMs = dr.latencyMs;
            summary.errorMsg = dr.errorMsg;
        }
    }

    private List<Map<String, Object>> filterByCooldown(StrategyRadar radar, List<Map<String, Object>> rows) {
        if (radar.getCooldownSec() <= 0 || rows.isEmpty()) {
            return rows;
        }
        List<Map<String, Object>> out = new ArrayList<>();
        for (Map<String, Object> row : rows) {
            String sym = String.valueOf(row.getOrDefault("symbol", ""));
            if (sym.isBlank() || !isCooling(radar, sym)) {
                out.add(row);
            }
        }
        return out;
    }

    private boolean isCooling(StrategyRadar radar, String symbol) {
        int cd = radar.getCooldownSec();
        String key = "radar:cd:" + radar.getId() + ":" + symbol;
        if (redis != null) {
            try {
                if (Boolean.TRUE.equals(redis.hasKey(key))) {
                    return true;
                }
                return false;
            } catch (Exception e) {
                log.debug("redis cooldown check failed, fallback PG radar={}: {}", radar.getId(), e.getMessage());
            }
        }
        try {
            // 与 radar_trigger_log.symbols_json 实际 schema 对齐：[{"symbol":"600519"}]，而非字符串数组。
            String symbolJson = toJson(List.of(Map.of("symbol", symbol)));
            return mapper.recentCooldownCount(radar.getId(), symbolJson, cd) > 0;
        } catch (Exception e) {
            log.debug("PG cooldown check failed radar={}: {}", radar.getId(), e.getMessage());
            return false;
        }
    }

    private void markCooldown(StrategyRadar radar, List<Map<String, Object>> rows) {
        if (radar.getCooldownSec() <= 0) {
            return;
        }
        if (redis != null) {
            Duration ttl = Duration.ofSeconds(radar.getCooldownSec());
            for (Map<String, Object> row : rows) {
                String sym = String.valueOf(row.getOrDefault("symbol", ""));
                if (sym.isBlank()) {
                    continue;
                }
                try {
                    redis.opsForValue().set("radar:cd:" + radar.getId() + ":" + sym, "1", ttl);
                } catch (Exception e) {
                    log.debug("redis cooldown mark failed radar={}: {}", radar.getId(), e.getMessage());
                }
            }
        }
    }

    private List<WebhookEndpoint> resolveEndpoints(StrategyRadar radar) {
        if (endpointService == null || radar.getEndpointIdsJson() == null || radar.getEndpointIdsJson().isBlank()) {
            return List.of();
        }
        List<String> ids = parseStringList(radar.getEndpointIdsJson());
        return endpointService.resolveOwnedEnabled(radar.getUserId(), ids);
    }

    private record DeliveryResult(boolean delivered, Integer statusCode, Long latencyMs, String errorMsg) {
    }

    private DeliveryResult dispatchOne(StrategyRadar radar, List<Map<String, Object>> symbols,
                                       WebhookEndpoint ep, String fallbackChannel, String eventType) {
        long triggerTs = System.currentTimeMillis();
        String ch = ep != null ? ep.getEndpointType() : fallbackChannel;
        Map<String, Object> payload = new LinkedHashMap<>();
        payload.put("user_id", radar.getUserId());
        payload.put("radar_id", radar.getId());
        payload.put("radar_name", radar.getName());
        payload.put("channel", ch);
        payload.put("event_type", eventType);
        payload.put("market", radar.getMarket());
        payload.put("symbols", symbols);
        payload.put("trigger_ts", triggerTs);
        if (ep != null) {
            payload.put("endpoint_type", ep.getEndpointType());
            payload.put("target_url", ep.getUrl());
            payload.put("target_secret", endpointService.decryptSecret(ep.getSecret()));
            payload.put("template_body", ep.getTemplateBody() == null ? "" : ep.getTemplateBody());
        }

        boolean delivered = false;
        Integer statusCode = null;
        Long latencyMs = null;
        String errorMsg = null;
        try {
            Map<String, Object> resp = hookPusher.push(payload);
            delivered = Integer.valueOf(0).equals(resp.get("code"));
            @SuppressWarnings("unchecked")
            Map<String, Object> data = resp.get("data") instanceof Map<?, ?> m
                    ? (Map<String, Object>) m : Map.of();
            if (data.get("status_code") instanceof Number n) {
                statusCode = n.intValue();
            }
            if (data.get("latency_ms") instanceof Number n) {
                latencyMs = n.longValue();
            }
            if (!delivered) {
                errorMsg = truncate(String.valueOf(resp.getOrDefault("msg", "push failed")), 250);
            }
        } catch (Exception ex) {
            delivered = false;
            errorMsg = truncate(ex.getMessage(), 250);
        }

        RadarTriggerLog entry = new RadarTriggerLog();
        entry.setRadarId(radar.getId());
        entry.setUserId(radar.getUserId());
        entry.setEventType(eventType);
        entry.setSymbolsJson(toJson(symbols));
        entry.setHitCount(symbols.size());
        entry.setChannel(ch);
        if (ep != null) {
            entry.setEndpointId(ep.getId());
            entry.setEndpointName(ep.getName());
        }
        entry.setDelivered(delivered ? 1 : 0);
        entry.setStatusCode(statusCode);
        entry.setLatencyMs(latencyMs);
        entry.setErrorMsg(errorMsg);
        mapper.insertLog(entry);
        return new DeliveryResult(delivered, statusCode, latencyMs, errorMsg);
    }

    /** A 股交易时段门控（兼容旧调用；等价 isTradingHours("A_SHARE", now)）。 */
    static boolean isChinaTradingHours(ZonedDateTime cstNow) {
        return isTradingHours("A_SHARE", cstNow);
    }

    static boolean isTradingHours(String market) {
        return isTradingHours(market, ZonedDateTime.now());
    }

    /** 多市场交易时段门控：A_SHARE/HK/US 按交易所本地时区，CRYPTO 7×24。 */
    static boolean isTradingHours(String market, ZonedDateTime now) {
        String mkt = market == null ? "A_SHARE" : market.trim().toUpperCase(Locale.ROOT);
        switch (mkt) {
            case "CRYPTO":
                return true;
            case "HK": {
                ZonedDateTime t = now.withZoneSameInstant(ZoneId.of("Asia/Hong_Kong"));
                return inWeekdayWindow(t, 9, 30, 12, 0) || inWeekdayWindow(t, 13, 0, 16, 0);
            }
            case "US": {
                ZonedDateTime t = now.withZoneSameInstant(ZoneId.of("America/New_York"));
                return inWeekdayWindow(t, 9, 30, 16, 0);
            }
            case "A_SHARE":
            default: {
                ZonedDateTime t = now.withZoneSameInstant(CST);
                return inWeekdayWindow(t, 9, 25, 11, 30) || inWeekdayWindow(t, 13, 0, 15, 0);
            }
        }
    }

    private static boolean inWeekdayWindow(ZonedDateTime t, int startHour, int startMin, int endHour, int endMin) {
        DayOfWeek dow = t.getDayOfWeek();
        if (dow == DayOfWeek.SATURDAY || dow == DayOfWeek.SUNDAY) {
            return false;
        }
        LocalTime lt = t.toLocalTime();
        LocalTime start = LocalTime.of(startHour, startMin);
        LocalTime end = LocalTime.of(endHour, endMin);
        return !lt.isBefore(start) && !lt.isAfter(end);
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
            if (r.getTradingHoursOnly() == 1 && !isTradingHours(r.getMarket())) {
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

    private static Map<String, Object> parseMap(String json) {
        if (json == null || json.isBlank()) {
            return Map.of();
        }
        try {
            return OM.readValue(json, new TypeReference<>() {});
        } catch (Exception e) {
            return Map.of();
        }
    }

    private static List<Map<String, Object>> parseMapList(String json) {
        if (json == null || json.isBlank()) {
            return List.of();
        }
        try {
            return OM.readValue(json, new TypeReference<>() {});
        } catch (Exception e) {
            return List.of();
        }
    }

    private static List<String> parseStringList(String json) {
        if (json == null || json.isBlank()) {
            return List.of();
        }
        try {
            return OM.readValue(json, new TypeReference<>() {});
        } catch (Exception e) {
            return List.of();
        }
    }

    private static Set<String> parseStringSet(String json) {
        if (json == null || json.isBlank()) {
            return Set.of();
        }
        try {
            List<String> list = OM.readValue(json, new TypeReference<>() {});
            return new LinkedHashSet<>(list);
        } catch (Exception e) {
            return Set.of();
        }
    }

    private static String toJson(Object obj) {
        try {
            return OM.writeValueAsString(obj);
        } catch (Exception e) {
            return "[]";
        }
    }

    private static String truncate(String s, int max) {
        if (s == null) {
            return null;
        }
        return s.length() <= max ? s : s.substring(0, max);
    }
}
