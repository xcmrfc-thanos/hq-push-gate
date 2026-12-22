package com.hqpush.flink.function;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.contract.hqv1.AlertEvent;
import com.hqpush.contract.hqv1.RuleMsg;
import com.hqpush.contract.hqv1.RuleType;
import com.hqpush.contract.hqv1.Tick;
import com.hqpush.flink.serde.ProtoTypeSerializer;
import org.apache.flink.api.common.state.MapState;
import org.apache.flink.api.common.state.MapStateDescriptor;
import org.apache.flink.api.common.functions.OpenContext;
import org.apache.flink.api.common.state.StateTtlConfig;
import org.apache.flink.api.common.typeinfo.Types;
import org.apache.flink.metrics.Counter;
import org.apache.flink.metrics.Gauge;
import org.apache.flink.metrics.MetricGroup;
import org.apache.flink.streaming.api.functions.co.KeyedCoProcessFunction;
import org.apache.flink.util.Collector;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.slf4j.MDC;

import java.time.Duration;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * 价格规则匹配（Wave 3 W3-A1）：ticks/rules 统一 keyBy(market:symbol) 后
 * {@link KeyedCoProcessFunction} 本地规则状态匹配（无 BroadcastState / 无 applyToKeyedState）。
 *
 * 状态机不变量：
 * - 单 Key 局部性：规则与运行态均归属当前 market:symbol Key，规则变更 O(1) 状态读写；
 * - 版本单调与防复活：UPSERT/DELETE 均校验版本 >= max(existingVer, deletedVer)，
 *   删除版本持久 7 天，旧版本乱序丢弃、已删规则不被迟到 UPSERT 复活；
 * - 生命周期与冷却前置：expire_at / session 与 cooldownSec 在 window_sec 脉冲分支之前执行；
 * - 过期清理：带 expire_at 的规则注册事件时间清理定时器，运行态配置 30 天 TTL；
 * - 非 Kryo 序列化：RuleMsg 状态使用 ProtoTypeSerializer。
 */
public class RuleMatchFunction extends KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent> {

    private static final Logger LOG = LoggerFactory.getLogger(RuleMatchFunction.class);
    private static final ObjectMapper MAPPER = new ObjectMapper();

    private static final StateTtlConfig RUNTIME_TTL = StateTtlConfig
            .newBuilder(Duration.ofDays(30))
            .setUpdateType(StateTtlConfig.UpdateType.OnCreateAndWrite)
            .setStateVisibility(StateTtlConfig.StateVisibility.NeverReturnExpired)
            .cleanupInRocksdbCompactFilter(1000)
            .build();

    private static final StateTtlConfig DELETED_VER_TTL = StateTtlConfig
            .newBuilder(Duration.ofDays(7))
            .setUpdateType(StateTtlConfig.UpdateType.OnCreateAndWrite)
            .setStateVisibility(StateTtlConfig.StateVisibility.NeverReturnExpired)
            .cleanupInRocksdbCompactFilter(1000)
            .build();

    private static final MapStateDescriptor<String, RuleMsg> RULES_DESC =
            new MapStateDescriptor<>("rules", Types.STRING,
                    ProtoTypeSerializer.typeInformation(RuleMsg.class));
    private static final MapStateDescriptor<String, Long> DELETED_VER_DESC =
            withTtl(new MapStateDescriptor<>("deletedVer", Types.STRING, Types.LONG), DELETED_VER_TTL);
    private static final MapStateDescriptor<String, Long> LAST_TRIGGER_DESC =
            withTtl(new MapStateDescriptor<>("lastTrigger", Types.STRING, Types.LONG), RUNTIME_TTL);
    private static final MapStateDescriptor<String, Boolean> ONCE_FIRED_DESC =
            withTtl(new MapStateDescriptor<>("onceFired", Types.STRING, Types.BOOLEAN), RUNTIME_TTL);
    private static final MapStateDescriptor<String, Double> SPIKE_PRICE_DESC =
            withTtl(new MapStateDescriptor<>("spikeRefPrice", Types.STRING, Types.DOUBLE), RUNTIME_TTL);
    private static final MapStateDescriptor<String, Long> SPIKE_TS_DESC =
            withTtl(new MapStateDescriptor<>("spikeRefTs", Types.STRING, Types.LONG), RUNTIME_TTL);

    private static <V> MapStateDescriptor<String, V> withTtl(
            MapStateDescriptor<String, V> desc, StateTtlConfig ttl) {
        desc.enableTimeToLive(ttl);
        return desc;
    }

    /** 当前 key(market:symbol) 的规则表：ruleId -> 最新版本规则。 */
    private transient MapState<String, RuleMsg> rules;
    /** 删除版本墓碑：ruleId -> 已删除版本（7 天 TTL 防迟到 UPSERT 复活）。 */
    private transient MapState<String, Long> deletedVer;
    /** 冷却状态：ruleId -> 上次触发时间（秒）。 */
    private transient MapState<String, Long> lastTrigger;
    /** 单次触发状态（once=true）：ruleId:version -> 是否已触发过。 */
    private transient MapState<String, Boolean> onceFired;
    /** 脉冲窗口基准：ruleId -> 窗口起点价/时间。 */
    private transient MapState<String, Double> spikeRefPrice;
    private transient MapState<String, Long> spikeRefTs;

    /** condition JSON 解析缓存（ruleId -> JsonNode，规则更新/删除时失效）。 */
    private transient Map<String, JsonNode> conditionCache;

    /** 当前算子活跃规则数（Gauge 指标源，所有状态变更后同步更新）。 */
    private transient AtomicInteger activeRuleCount;
    /** 规则命中总数 Counter（每次输出 AlertEvent 递增）。 */
    private transient Counter hitTotalCounter;
    /** 过期规则清理总数 Counter（onTimer 清理一条过期规则递增）。 */
    private transient Counter expiredCleanupTotalCounter;

    @Override
    public void open(OpenContext openContext) {
        rules = getRuntimeContext().getMapState(RULES_DESC);
        deletedVer = getRuntimeContext().getMapState(DELETED_VER_DESC);
        lastTrigger = getRuntimeContext().getMapState(LAST_TRIGGER_DESC);
        onceFired = getRuntimeContext().getMapState(ONCE_FIRED_DESC);
        spikeRefPrice = getRuntimeContext().getMapState(SPIKE_PRICE_DESC);
        spikeRefTs = getRuntimeContext().getMapState(SPIKE_TS_DESC);
        conditionCache = new HashMap<>();
        activeRuleCount = new AtomicInteger(countActiveRules());
        MetricGroup metricGroup = getRuntimeContext().getMetricGroup();
        if (metricGroup != null) {
            metricGroup.gauge("ruleActiveRules", new Gauge<Integer>() {
                @Override
                public Integer getValue() {
                    return activeRuleCount.get();
                }
            });
            hitTotalCounter = metricGroup.counter("ruleHitTotal");
            expiredCleanupTotalCounter = metricGroup.counter("ruleExpiredCleanupTotal");
        }
    }

    private int countActiveRules() {
        int count = 0;
        try {
            for (String ignored : rules.keys()) {
                count++;
            }
        } catch (Exception ex) {
            LOG.debug("count active rules failed", ex);
        }
        return count;
    }

    private void recordHit() {
        if (hitTotalCounter != null) {
            hitTotalCounter.inc();
        }
    }

    private void recordExpiredCleanup() {
        if (expiredCleanupTotalCounter != null) {
            expiredCleanupTotalCounter.inc();
        }
    }

    private void adjustActiveRuleCount(int delta) {
        if (activeRuleCount == null) {
            activeRuleCount = new AtomicInteger(countActiveRules());
            return;
        }
        activeRuleCount.updateAndGet(v -> Math.max(0, v + delta));
    }

    @Override
    public void processElement1(Tick tick, Context ctx, Collector<AlertEvent> out) throws Exception {
        String traceId = tick.getTraceId() == null ? "" : tick.getTraceId();
        try {
            if (!traceId.isEmpty()) {
                MDC.put("trace_id", traceId);
            }
            long ts = tick.getTimestampMs();
            long nowSec = ts / 1000L;
            for (Map.Entry<String, RuleMsg> entry : rules.entries()) {
                RuleMsg rule = entry.getValue();
                if (rule == null) {
                    continue;
                }
                JsonNode c = condition(rule);
                if (c == null) {
                    continue;
                }
                long expireAt = c.path("expire_at").asLong(0L);
                if (expireAt > 0 && ts > expireAt) {
                    continue;
                }
                String onceKey = rule.getRuleId() + ":" + rule.getVersion();
                boolean firedOnce = Boolean.TRUE.equals(onceFired.get(onceKey));
                if (!RuleConditions.withinOverlayLifecycle(
                        c, ts, firedOnce, rule.getMarket().name())) {
                    continue;
                }
                // 冷却检查前置：脉冲规则不可绕过 cooldownSec
                Long last = lastTrigger.get(rule.getRuleId());
                if (last != null && nowSec - last < rule.getCooldownSec()) {
                    continue;
                }
                // 脉冲窗口规则：窗口基准滚动，期满按方向比较
                if (rule.getType() == RuleType.PCT_CHANGE && c.path("window_sec").asInt(0) > 0) {
                    String sk = rule.getRuleId();
                    Double refP = spikeRefPrice.get(sk);
                    Long refT = spikeRefTs.get(sk);
                    if (refP == null || refT == null || refP <= 0) {
                        // refP<=0 无法计算涨跌幅，重置基准避免 NaN/Infinity
                        spikeRefPrice.put(sk, tick.getLastPrice());
                        spikeRefTs.put(sk, ts);
                        continue;
                    }
                    long winMs = c.path("window_sec").asLong(60) * 1000L;
                    if (ts - refT > winMs * 2) {
                        // 跨午休/隔夜：时间跨度过大，直接重置窗口基准，绝不误报“60s 拉升”
                        spikeRefPrice.put(sk, tick.getLastPrice());
                        spikeRefTs.put(sk, ts);
                        continue;
                    }
                    if (ts - refT < winMs) {
                        continue; // 窗口未满
                    }
                    String dir = c.path("direction").asText("both");
                    double th = c.path("threshold").asDouble();
                    if (RuleConditions.spikeTriggered(dir, th, refP, tick.getLastPrice())) {
                        lastTrigger.put(rule.getRuleId(), nowSec);
                        if (c.path("once").asBoolean(false)) {
                            onceFired.put(onceKey, Boolean.TRUE);
                        }
                        double windowPct = (tick.getLastPrice() - refP) / refP * 100.0;
                        String detail = String.format(Locale.ROOT,
                                "{\"rule_type\":\"PCT_CHANGE\",\"spike\":true,"
                                        + "\"direction\":\"%s\",\"window_sec\":%d,"
                                        + "\"window_pct\":%.4f,\"changeRate\":%.4f,"
                                        + "\"ref\":%.4f,\"last\":%.4f,\"ts\":%d}",
                                dir, c.path("window_sec").asInt(60),
                                windowPct, windowPct, refP, tick.getLastPrice(), ts);
                        boolean falling = windowPct < 0 && !"up".equals(dir);
                        recordHit();
                        out.collect(AlertEvent.newBuilder()
                                .setEventId("r" + rule.getRuleId() + "-v" + rule.getVersion()
                                        + "-w" + nowSec)
                                .setRuleId(rule.getRuleId())
                                .setVersion(rule.getVersion())
                                .setMarket(rule.getMarket())
                                .setSymbol(rule.getSymbol())
                                .setTitle(rule.getSymbol()
                                        + ("down".equals(dir) || falling ? " 快速跳水" : " 快速拉升"))
                                .setDetailJson(detail)
                                .setTriggerTs(ts)
                                .setTraceId(traceId)
                                .build());
                    }
                    spikeRefPrice.put(sk, tick.getLastPrice());
                    spikeRefTs.put(sk, ts);
                    continue;
                }
                if (!matched(rule, c, tick)) {
                    continue;
                }
                lastTrigger.put(rule.getRuleId(), nowSec);
                if (c.path("once").asBoolean(false)) {
                    onceFired.put(onceKey, Boolean.TRUE);
                }
                recordHit();
                out.collect(AlertEvent.newBuilder()
                        .setEventId("r" + rule.getRuleId() + "-v" + rule.getVersion()
                                + "-w" + nowSec)
                        .setRuleId(rule.getRuleId())
                        .setVersion(rule.getVersion())
                        .setMarket(rule.getMarket())
                        .setSymbol(rule.getSymbol())
                        .setTitle(rule.getSymbol() + " 价格预警")
                        .setDetailJson(detail(rule, tick))
                        .setTriggerTs(ts)
                        .setTraceId(traceId)
                        .build());
            }
        } finally {
            MDC.remove("trace_id");
        }
    }

    @Override
    public void processElement2(RuleMsg rule, Context ctx, Collector<AlertEvent> out) throws Exception {
        String ruleId = rule.getRuleId();
        if (ruleId == null || ruleId.isEmpty()) {
            return;
        }
        boolean delete = "DELETE".equals(rule.getOp());
        RuleMsg cur = rules.get(ruleId);
        long existingVer = cur == null ? 0L : cur.getVersion();
        Long delBox = deletedVer.get(ruleId);
        long delVer = delBox == null ? 0L : delBox;
        long maxVer = Math.max(existingVer, delVer);
        // 旧版本乱序到达直接丢弃
        if (rule.getVersion() < maxVer) {
            return;
        }
        if (delete) {
            rules.remove(ruleId);
            if (cur != null) {
                adjustActiveRuleCount(-1);
            }
            clearRuleState(ruleId);
            if (rule.getVersion() > delVer) {
                deletedVer.put(ruleId, rule.getVersion());
            }
            return;
        }
        // 已删除规则永不被相同/更旧版本的迟到 UPSERT 复活
        if (delBox != null && rule.getVersion() <= delVer) {
            return;
        }
        // 同版本/旧版本 UPSERT 幂等丢弃
        if (cur != null && rule.getVersion() <= existingVer) {
            return;
        }
        rules.put(ruleId, rule);
        if (cur == null) {
            adjustActiveRuleCount(1);
        }
        conditionCache.remove(ruleId);
        clearRuleState(ruleId);
        long expireAt = parseExpireAt(rule.getCondition());
        if (expireAt > 0) {
            ctx.timerService().registerEventTimeTimer(expireAt);
        }
    }

    @Override
    public void onTimer(long timestamp, OnTimerContext ctx, Collector<AlertEvent> out) throws Exception {
        List<String> expired = new ArrayList<>();
        for (Map.Entry<String, RuleMsg> e : rules.entries()) {
            RuleMsg r = e.getValue();
            if (r == null) {
                continue;
            }
            long exp = parseExpireAt(r.getCondition());
            if (exp > 0 && exp <= timestamp) {
                expired.add(r.getRuleId());
            }
        }
        for (String id : expired) {
            RuleMsg removed = rules.get(id);
            rules.remove(id);
            clearRuleState(id);
            if (removed != null) {
                adjustActiveRuleCount(-1);
                recordExpiredCleanup();
                Long delBox = deletedVer.get(id);
                long delVer = delBox == null ? 0L : delBox;
                if (removed.getVersion() > delVer) {
                    deletedVer.put(id, removed.getVersion());
                }
            }
        }
    }

    private JsonNode condition(RuleMsg rule) {
        JsonNode c = conditionCache.get(rule.getRuleId());
        if (c != null) {
            return c;
        }
        try {
            c = MAPPER.readTree(rule.getCondition());
            conditionCache.put(rule.getRuleId(), c);
            return c;
        } catch (Exception ex) {
            LOG.warn("bad rule condition, ruleId={}", rule.getRuleId(), ex);
            return null;
        }
    }

    private static long parseExpireAt(String condition) {
        if (condition == null || condition.isEmpty()) {
            return 0L;
        }
        try {
            return MAPPER.readTree(condition).path("expire_at").asLong(0L);
        } catch (Exception ex) {
            return 0L;
        }
    }

    /** 规则删除/版本切换/过期清理：清理该规则在当前 key 的运行态（防长期运行状态膨胀）。 */
    private void clearRuleState(String ruleId) throws Exception {
        lastTrigger.remove(ruleId);
        spikeRefPrice.remove(ruleId);
        spikeRefTs.remove(ruleId);
        conditionCache.remove(ruleId);
        String prefix = ruleId + ":";
        List<String> stale = new ArrayList<>();
        for (String k : onceFired.keys()) {
            if (k.startsWith(prefix)) {
                stale.add(k);
            }
        }
        for (String k : stale) {
            onceFired.remove(k);
        }
    }

    /** 结构化条件匹配；委托纯函数便于单测。 */
    private boolean matched(RuleMsg rule, JsonNode c, Tick tick) {
        try {
            return RuleConditions.match(rule, c, tick);
        } catch (Exception ex) {
            LOG.warn("bad rule condition, ruleId={}", rule.getRuleId(), ex);
            return false;
        }
    }

    private String detail(RuleMsg rule, Tick tick) {
        double preClose = tick.getPreClose();
        double last = tick.getLastPrice();
        double changeRate = preClose > 0 ? (last - preClose) / preClose * 100.0 : 0.0;
        return String.format(Locale.ROOT,
                "{\"rule_type\":\"%s\",\"last\":%.4f,\"pre_close\":%.4f,"
                        + "\"changeRate\":%.4f,\"ts\":%d}",
                rule.getType(), last, preClose, changeRate, tick.getTimestampMs());
    }
}
