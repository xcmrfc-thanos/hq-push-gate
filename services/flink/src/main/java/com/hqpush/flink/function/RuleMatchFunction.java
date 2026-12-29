package com.hqpush.flink.function;

import com.hqpush.contract.hqv1.AlertEvent;
import com.hqpush.contract.hqv1.RuleMsg;
import com.hqpush.contract.hqv1.Tick;
import com.hqpush.flink.serde.ProtoTypeSerializer;
import com.hqpush.rulecore.parser.ConditionParser;
import com.hqpush.rulecore.parser.ParsedCondition;
import com.hqpush.rulecore.spec.ConditionSpec;
import com.hqpush.rulecore.spec.LifecyclePolicy;
import com.hqpush.rulecore.spec.PctChangeSpec;
import com.hqpush.rulecore.spec.QuoteSnapshot;
import org.apache.flink.api.common.functions.OpenContext;
import org.apache.flink.api.common.state.ListState;
import org.apache.flink.api.common.state.ListStateDescriptor;
import org.apache.flink.api.common.state.MapState;
import org.apache.flink.api.common.state.MapStateDescriptor;
import org.apache.flink.api.common.state.StateTtlConfig;
import org.apache.flink.api.common.typeinfo.TypeInformation;
import org.apache.flink.api.common.typeinfo.Types;
import org.apache.flink.metrics.Counter;
import org.apache.flink.metrics.MetricGroup;
import org.apache.flink.runtime.state.FunctionInitializationContext;
import org.apache.flink.runtime.state.FunctionSnapshotContext;
import org.apache.flink.streaming.api.checkpoint.CheckpointedFunction;
import org.apache.flink.streaming.api.functions.co.KeyedCoProcessFunction;
import org.apache.flink.util.Collector;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.slf4j.MDC;

import java.time.Duration;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;

/**
 * 实时行情规则匹配算子：ticks 与 rules 统一 {@code keyBy(market:symbol)} 后由
 * {@link KeyedCoProcessFunction} 执行本地状态匹配（参见 {@code docs/architecture/03-data-and-contracts.md}
 * 与 {@code docs/architecture/07-adr.md}）。
 *
 * <p>核心不变量：规则经 {@link ConditionParser} 预编译缓存不可变 {@link ParsedCondition} AST（热路径零 JSON
 * 解析）；UPSERT/DELETE 按版本号单调推进并保留 7 天删除墓碑防复活；生命周期与冷却前置校验；
 * 活跃规则数 Gauge 随算子状态 Checkpoint 持久化恢复，不在 {@code open()} 中访问 keyed state。</p>
 */
public class RuleMatchFunction
        extends KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent>
        implements CheckpointedFunction {

    private static final long serialVersionUID = 1L;
    private static final Logger LOG = LoggerFactory.getLogger(RuleMatchFunction.class);

    private static final StateTtlConfig RUNTIME_TTL = ttlConfig(Duration.ofDays(30));
    private static final StateTtlConfig DELETED_VER_TTL = ttlConfig(Duration.ofDays(7));

    private static StateTtlConfig ttlConfig(Duration ttl) {
        return StateTtlConfig.newBuilder(ttl)
                .setUpdateType(StateTtlConfig.UpdateType.OnCreateAndWrite)
                .setStateVisibility(StateTtlConfig.StateVisibility.NeverReturnExpired)
                .cleanupInRocksdbCompactFilter(1000)
                .build();
    }

    private static final MapStateDescriptor<String, RuleMsg> RULES_DESC =
            new MapStateDescriptor<>("rules", Types.STRING,
                    ProtoTypeSerializer.typeInformation(RuleMsg.class));
    private static final MapStateDescriptor<String, Long> DELETED_VER_DESC =
            withTtl("deletedVer", Types.LONG, DELETED_VER_TTL);
    private static final MapStateDescriptor<String, Long> LAST_TRIGGER_DESC =
            withTtl("lastTrigger", Types.LONG, RUNTIME_TTL);
    private static final MapStateDescriptor<String, Boolean> ONCE_FIRED_DESC =
            withTtl("onceFired", Types.BOOLEAN, RUNTIME_TTL);
    private static final MapStateDescriptor<String, SpikeSlidingWindow> SPIKE_WINDOW_DESC =
            withTtl("spikeWindow", TypeInformation.of(SpikeSlidingWindow.class), RUNTIME_TTL);
    private static final ListStateDescriptor<Integer> ACTIVE_COUNT_DESC =
            new ListStateDescriptor<>("ruleActiveCount", Types.INT);

    private static <V> MapStateDescriptor<String, V> withTtl(
            String name, TypeInformation<V> type, StateTtlConfig ttl) {
        MapStateDescriptor<String, V> desc = new MapStateDescriptor<>(name, Types.STRING, type);
        desc.enableTimeToLive(ttl);
        return desc;
    }

    private transient MapState<String, RuleMsg> rules;
    private transient MapState<String, Long> deletedVer;
    private transient MapState<String, Long> lastTrigger;
    private transient MapState<String, Boolean> onceFired;
    private transient MapState<String, SpikeSlidingWindow> spikeWindows;
    private transient ListState<Integer> activeCountState;

    private transient Map<String, Optional<ParsedCondition>> conditionCache;
    private transient AtomicInteger activeRuleCount;
    private transient AtomicLong eventSeq;
    private transient Counter hitTotalCounter;
    private transient Counter expiredCleanupTotalCounter;

    @Override
    public void initializeState(FunctionInitializationContext context) throws Exception {
        activeCountState = context.getOperatorStateStore().getListState(ACTIVE_COUNT_DESC);
        int restored = 0;
        if (context.isRestored()) {
            for (Integer count : activeCountState.get()) {
                if (count != null && count > 0) {
                    restored += count;
                }
            }
        }
        activeRuleCount = new AtomicInteger(restored);
    }

    @Override
    public void snapshotState(FunctionSnapshotContext context) throws Exception {
        if (activeCountState != null) {
            activeCountState.update(List.of(activeRuleCount == null ? 0 : activeRuleCount.get()));
        }
    }

    @Override
    public void open(OpenContext openContext) {
        rules = getRuntimeContext().getMapState(RULES_DESC);
        deletedVer = getRuntimeContext().getMapState(DELETED_VER_DESC);
        lastTrigger = getRuntimeContext().getMapState(LAST_TRIGGER_DESC);
        onceFired = getRuntimeContext().getMapState(ONCE_FIRED_DESC);
        spikeWindows = getRuntimeContext().getMapState(SPIKE_WINDOW_DESC);
        conditionCache = new HashMap<>();
        eventSeq = new AtomicLong(0L);
        if (activeRuleCount == null) {
            activeRuleCount = new AtomicInteger(0);
        }
        MetricGroup metricGroup = getRuntimeContext().getMetricGroup();
        if (metricGroup != null) {
            metricGroup.gauge("ruleActiveRules", activeRuleCount::get);
            hitTotalCounter = metricGroup.counter("ruleHitTotal");
            expiredCleanupTotalCounter = metricGroup.counter("ruleExpiredCleanupTotal");
        }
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
            QuoteSnapshot snap = AlertEventBuilder.toQuoteSnapshot(tick, ts);
            for (Map.Entry<String, RuleMsg> entry : rules.entries()) {
                RuleMsg rule = entry.getValue();
                if (rule == null) {
                    continue;
                }
                ParsedCondition parsed = parsedCondition(rule);
                if (parsed == null) {
                    continue;
                }
                LifecyclePolicy lifecycle = parsed.lifecycle();
                String onceKey = rule.getRuleId() + ":" + rule.getVersion();
                if (!lifecycle.isActive(ts, Boolean.TRUE.equals(onceFired.get(onceKey)),
                        rule.getMarket().name())) {
                    continue;
                }
                Long last = lastTrigger.get(rule.getRuleId());
                boolean inCooldown = last != null && nowSec - last < rule.getCooldownSec();
                ConditionSpec spec = parsed.spec();
                if (spec instanceof PctChangeSpec pctSpec && pctSpec.isSpike()) {
                    handleSpike(rule, pctSpec, lifecycle, onceKey, inCooldown, tick, ts, nowSec, traceId, out);
                    continue;
                }
                if (inCooldown) {
                    continue;
                }
                if (!spec.matches(snap, rule.getMarket().name(), rule.getSymbol())) {
                    continue;
                }
                lastTrigger.put(rule.getRuleId(), nowSec);
                if (lifecycle.once()) {
                    onceFired.put(onceKey, Boolean.TRUE);
                }
                recordHit();
                out.collect(AlertEventBuilder.standardAlert(
                        rule, tick, ts, nowSec, eventSeq.incrementAndGet(), traceId));
            }
        } finally {
            MDC.remove("trace_id");
        }
    }

    private void handleSpike(
            RuleMsg rule, PctChangeSpec pctSpec, LifecyclePolicy lifecycle, String onceKey,
            boolean inCooldown, Tick tick, long ts, long nowSec, String traceId,
            Collector<AlertEvent> out) throws Exception {
        double lastPrice = tick.getLastPrice();
        if (!Double.isFinite(lastPrice) || lastPrice <= 0.0) {
            return;
        }
        String sk = rule.getRuleId();
        int windowSec = pctSpec.windowSec();
        long winMs = windowSec * 1000L;
        SpikeSlidingWindow win = spikeWindows.get(sk);
        if (win == null) { win = new SpikeSlidingWindow(); }
        long latestTs = win.isEmpty() ? ts : Math.max(ts, win.latestTimestamp());
        long cutoff = latestTs - winMs;
        win.evictOlderThan(cutoff);
        if (ts < cutoff) { return; }
        double baseline = win.selectBaseline(pctSpec.direction(), lastPrice);
        if (!inCooldown && Double.isFinite(baseline) && pctSpec.toSpikeSpec().matches(baseline, lastPrice)) {
            lastTrigger.put(rule.getRuleId(), nowSec);
            if (lifecycle.once()) { onceFired.put(onceKey, Boolean.TRUE); }
            recordHit();
            out.collect(AlertEventBuilder.spikeAlert(
                    rule, pctSpec.direction(), windowSec, baseline, lastPrice,
                    ts, nowSec, eventSeq.incrementAndGet(), traceId));
            win.resetTo(ts, lastPrice);
        } else {
            win.add(ts, lastPrice);
        }
        spikeWindows.put(sk, win);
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
        if (rule.getVersion() < Math.max(existingVer, delVer)) {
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
        if ((delBox != null && rule.getVersion() <= delVer)
                || (cur != null && rule.getVersion() <= existingVer)) {
            return;
        }
        rules.put(ruleId, rule);
        if (cur == null) {
            adjustActiveRuleCount(1);
        }
        clearRuleState(ruleId);
        Optional<ParsedCondition> compiled = compileCondition(rule);
        conditionCache.put(ruleId, compiled);
        long expireAt = compiled.map(p -> p.lifecycle().expireAtMs()).orElse(0L);
        if (expireAt > 0) {
            ctx.timerService().registerEventTimeTimer(expireAt);
        }
    }

    @Override
    public void onTimer(long timestamp, OnTimerContext ctx, Collector<AlertEvent> out) throws Exception {
        List<String> expired = new ArrayList<>();
        for (Map.Entry<String, RuleMsg> e : rules.entries()) {
            RuleMsg r = e.getValue();
            if (r == null) { continue; }
            ParsedCondition parsed = parsedCondition(r);
            long exp = parsed == null ? 0L : parsed.lifecycle().expireAtMs();
            if (exp > 0 && exp <= timestamp) { expired.add(r.getRuleId()); }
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

    private ParsedCondition parsedCondition(RuleMsg rule) {
        Optional<ParsedCondition> cached = conditionCache.get(rule.getRuleId());
        if (cached == null) {
            cached = compileCondition(rule);
            conditionCache.put(rule.getRuleId(), cached);
        }
        return cached.orElse(null);
    }

    private Optional<ParsedCondition> compileCondition(RuleMsg rule) {
        try {
            return Optional.of(ConditionParser.parse(rule.getType().name(), rule.getCondition()));
        } catch (Exception ex) {
            LOG.warn("skip invalid or unsupported realtime rule condition, ruleId={} type={}: {}",
                    rule.getRuleId(), rule.getType(), ex.getMessage());
            return Optional.empty();
        }
    }

    private void clearRuleState(String ruleId) throws Exception {
        lastTrigger.remove(ruleId);
        spikeWindows.remove(ruleId);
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

    private void recordHit() {
        if (hitTotalCounter != null) { hitTotalCounter.inc(); }
    }

    private void recordExpiredCleanup() {
        if (expiredCleanupTotalCounter != null) { expiredCleanupTotalCounter.inc(); }
    }

    int activeRuleCount() {
        return activeRuleCount == null ? 0 : activeRuleCount.get();
    }

    private void adjustActiveRuleCount(int delta) {
        if (activeRuleCount == null) {
            activeRuleCount = new AtomicInteger(Math.max(0, delta));
        } else {
            activeRuleCount.updateAndGet(v -> Math.max(0, v + delta));
        }
    }
}
