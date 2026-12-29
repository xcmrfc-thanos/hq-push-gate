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
import org.apache.flink.api.common.state.ValueState;
import org.apache.flink.api.common.state.ValueStateDescriptor;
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
 * <p>热路径状态与分配约束：规则预编译为不可变 {@link ParsedCondition}；仅 {@code once=true} 规则读取
 * {@code onceFired}（{@code ruleId -> firedVersion}，O(1) 清理）；标准规则先匹配再查冷却状态；
 * 同标的脉冲规则共享单个 {@code ValueState<SpikeSlidingWindow>} 并直接基于 {@link PctChangeSpec} 判定。</p>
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
    private static final MapStateDescriptor<String, Long> ONCE_FIRED_DESC =
            withTtl("onceFired", Types.LONG, RUNTIME_TTL);
    private static final ValueStateDescriptor<SpikeSlidingWindow> SPIKE_WINDOW_DESC =
            withValueTtl("spikeWindow", TypeInformation.of(SpikeSlidingWindow.class), RUNTIME_TTL);
    private static final ListStateDescriptor<Integer> ACTIVE_COUNT_DESC =
            new ListStateDescriptor<>("ruleActiveCount", Types.INT);

    private static <V> MapStateDescriptor<String, V> withTtl(
            String name, TypeInformation<V> type, StateTtlConfig ttl) {
        MapStateDescriptor<String, V> desc = new MapStateDescriptor<>(name, Types.STRING, type);
        desc.enableTimeToLive(ttl);
        return desc;
    }

    private static <V> ValueStateDescriptor<V> withValueTtl(
            String name, TypeInformation<V> type, StateTtlConfig ttl) {
        ValueStateDescriptor<V> desc = new ValueStateDescriptor<>(name, type);
        desc.enableTimeToLive(ttl);
        return desc;
    }

    private record ActiveSpikeRule(RuleMsg rule, PctChangeSpec spec, LifecyclePolicy lifecycle) {
    }

    private transient MapState<String, RuleMsg> rules;
    private transient MapState<String, Long> deletedVer;
    private transient MapState<String, Long> lastTrigger;
    private transient MapState<String, Long> onceFired;
    private transient ValueState<SpikeSlidingWindow> spikeWindow;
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
        spikeWindow = getRuntimeContext().getState(SPIKE_WINDOW_DESC);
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
            List<ActiveSpikeRule> activeSpikes = null;
            long maxSpikeWinMs = 0L;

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
                boolean alreadyFired = false;
                if (lifecycle.once()) {
                    Long firedVer = onceFired.get(rule.getRuleId());
                    alreadyFired = firedVer != null && firedVer == rule.getVersion();
                }
                if (!lifecycle.isActive(ts, alreadyFired, rule.getMarket().name())) {
                    continue;
                }
                ConditionSpec spec = parsed.spec();
                if (spec instanceof PctChangeSpec pctSpec && pctSpec.isSpike()) {
                    if (activeSpikes == null) {
                        activeSpikes = new ArrayList<>(4);
                    }
                    activeSpikes.add(new ActiveSpikeRule(rule, pctSpec, lifecycle));
                    long winMs = pctSpec.windowSec() * 1000L;
                    if (winMs > maxSpikeWinMs) {
                        maxSpikeWinMs = winMs;
                    }
                    continue;
                }
                if (!spec.matches(snap, rule.getMarket().name(), rule.getSymbol())) {
                    continue;
                }
                Long lastTs = lastTrigger.get(rule.getRuleId());
                if (lastTs != null && nowSec - (lastTs / 1000L) < rule.getCooldownSec()) {
                    continue;
                }
                lastTrigger.put(rule.getRuleId(), ts);
                if (lifecycle.once()) {
                    onceFired.put(rule.getRuleId(), rule.getVersion());
                }
                recordHit();
                out.collect(AlertEventBuilder.standardAlert(
                        rule, tick, ts, nowSec, eventSeq.incrementAndGet(), traceId));
            }

            if (activeSpikes != null) {
                evaluateSpikes(activeSpikes, maxSpikeWinMs, tick, ts, nowSec, traceId, out);
            }
        } finally {
            MDC.remove("trace_id");
        }
    }

    private void evaluateSpikes(
            List<ActiveSpikeRule> activeSpikes, long maxSpikeWinMs,
            Tick tick, long ts, long nowSec, String traceId,
            Collector<AlertEvent> out) throws Exception {
        double lastPrice = tick.getLastPrice();
        if (!Double.isFinite(lastPrice) || lastPrice <= 0.0) {
            return;
        }
        SpikeSlidingWindow win = spikeWindow.value();
        if (win == null) {
            win = new SpikeSlidingWindow();
        }
        long latestTs = win.isEmpty() ? ts : Math.max(ts, win.latestTimestamp());
        long maxCutoff = latestTs - maxSpikeWinMs;
        win.evictOlderThan(maxCutoff);
        if (ts < maxCutoff) {
            spikeWindow.update(win);
            return;
        }
        for (ActiveSpikeRule item : activeSpikes) {
            RuleMsg rule = item.rule();
            PctChangeSpec pctSpec = item.spec();
            int windowSec = pctSpec.windowSec();
            long ruleCutoff = latestTs - windowSec * 1000L;
            if (ts < ruleCutoff) {
                continue;
            }
            Long lastTs = lastTrigger.get(rule.getRuleId());
            if (lastTs != null && nowSec - (lastTs / 1000L) < rule.getCooldownSec()) {
                continue;
            }
            long effectiveCutoff = lastTs == null ? ruleCutoff : Math.max(ruleCutoff, lastTs);
            double baseline = win.selectBaselineSince(pctSpec.direction(), lastPrice, effectiveCutoff);
            if (Double.isFinite(baseline) && matchesSpike(pctSpec, baseline, lastPrice)) {
                lastTrigger.put(rule.getRuleId(), ts);
                if (item.lifecycle().once()) {
                    onceFired.put(rule.getRuleId(), rule.getVersion());
                }
                recordHit();
                out.collect(AlertEventBuilder.spikeAlert(
                        rule, pctSpec.direction(), windowSec, baseline, lastPrice,
                        ts, nowSec, eventSeq.incrementAndGet(), traceId));
            }
        }
        win.add(ts, lastPrice);
        spikeWindow.update(win);
    }

    private static boolean matchesSpike(PctChangeSpec spec, double basePrice, double last) {
        if (!Double.isFinite(basePrice) || !Double.isFinite(last) || basePrice <= 0.0) {
            return false;
        }
        Double thBox = spec.threshold();
        double thresholdPct = thBox == null ? 0.0 : thBox;
        double pct = (last - basePrice) / basePrice * 100.0;
        return switch (spec.direction()) {
            case "up" -> pct >= thresholdPct;
            case "down" -> pct <= -thresholdPct;
            default -> Math.abs(pct) >= thresholdPct;
        };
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
            boolean wasSpike = cur != null && isSpikeRule(cur);
            rules.remove(ruleId);
            if (cur != null) {
                adjustActiveRuleCount(-1);
            }
            clearRuleState(ruleId);
            if (wasSpike) {
                clearSpikeWindowIfUnused();
            }
            if (rule.getVersion() > delVer) {
                deletedVer.put(ruleId, rule.getVersion());
            }
            return;
        }
        if ((delBox != null && rule.getVersion() <= delVer)
                || (cur != null && rule.getVersion() <= existingVer)) {
            return;
        }
        boolean wasSpike = cur != null && isSpikeRule(cur);
        rules.put(ruleId, rule);
        if (cur == null) {
            adjustActiveRuleCount(1);
        }
        clearRuleState(ruleId);
        Optional<ParsedCondition> compiled = compileCondition(rule);
        conditionCache.put(ruleId, compiled);
        if (wasSpike && !isSpikeParsed(compiled.orElse(null))) {
            clearSpikeWindowIfUnused();
        }
        long expireAt = compiled.map(p -> p.lifecycle().expireAtMs()).orElse(0L);
        if (expireAt > 0) {
            ctx.timerService().registerEventTimeTimer(expireAt);
        }
    }

    @Override
    public void onTimer(long timestamp, OnTimerContext ctx, Collector<AlertEvent> out) throws Exception {
        List<RuleMsg> expired = new ArrayList<>();
        boolean hasRemainingSpike = false;
        boolean expiredHadSpike = false;
        for (Map.Entry<String, RuleMsg> e : rules.entries()) {
            RuleMsg r = e.getValue();
            if (r == null) {
                continue;
            }
            ParsedCondition parsed = parsedCondition(r);
            long exp = parsed == null ? 0L : parsed.lifecycle().expireAtMs();
            boolean spike = isSpikeParsed(parsed);
            if (exp > 0 && exp <= timestamp) {
                expired.add(r);
                expiredHadSpike |= spike;
            } else if (spike) {
                hasRemainingSpike = true;
            }
        }
        for (RuleMsg removed : expired) {
            String id = removed.getRuleId();
            rules.remove(id);
            clearRuleState(id);
            adjustActiveRuleCount(-1);
            recordExpiredCleanup();
            Long delBox = deletedVer.get(id);
            long delVer = delBox == null ? 0L : delBox;
            if (removed.getVersion() > delVer) {
                deletedVer.put(id, removed.getVersion());
            }
        }
        if (expiredHadSpike && !hasRemainingSpike) {
            spikeWindow.clear();
        }
    }

    private boolean isSpikeRule(RuleMsg rule) {
        return isSpikeParsed(parsedCondition(rule));
    }

    private static boolean isSpikeParsed(ParsedCondition parsed) {
        return parsed != null && parsed.spec() instanceof PctChangeSpec pct && pct.isSpike();
    }

    private void clearSpikeWindowIfUnused() throws Exception {
        for (Map.Entry<String, RuleMsg> e : rules.entries()) {
            RuleMsg r = e.getValue();
            if (r != null && isSpikeRule(r)) {
                return;
            }
        }
        spikeWindow.clear();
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
        onceFired.remove(ruleId);
        conditionCache.remove(ruleId);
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
