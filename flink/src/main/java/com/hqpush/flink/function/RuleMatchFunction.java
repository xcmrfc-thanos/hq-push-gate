package com.hqpush.flink.function;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.contract.hqv1.AlertEvent;
import com.hqpush.contract.hqv1.RuleMsg;
import com.hqpush.contract.hqv1.Tick;
import org.apache.flink.api.common.state.BroadcastState;
import org.apache.flink.api.common.state.MapState;
import org.apache.flink.api.common.state.MapStateDescriptor;
import org.apache.flink.api.common.state.ReadOnlyBroadcastState;
import org.apache.flink.api.common.state.StateDescriptor;
import org.apache.flink.configuration.Configuration;
import org.apache.flink.streaming.api.functions.co.KeyedBroadcastProcessFunction;
import org.apache.flink.util.Collector;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.slf4j.MDC;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/**
 * 价格规则匹配：tick（keyed by market:symbol）× rule_bcast（broadcast state）。
 *
 * 冻结约束（docs/07）：
 * - RuleMsg 不携带 user_ids，Flink 只判断命中，用户展开由 notify 完成；
 * - 规则版本按规则单调递增，旧版本被覆盖；
 * - 冷却状态（cool:{ruleId}）在本算子 MapState 中防抖；
 * - event_id = rule_id + rule_version + trigger_window（唯一事件键）。
 *
 * 性能/状态修复：
 * - 广播状态按 symbol 建内存二级索引，condition JSON 预解析（不再每 tick × 每 rule 重复 readTree）；
 * - 规则删除/版本更新时清理 lastTrigger/onceFired/spikeRef 状态，避免状态无限增长；
 * - 索引为 transient，Task 恢复后首次 processElement 从恢复的广播状态惰性重建。
 */
public class RuleMatchFunction extends KeyedBroadcastProcessFunction<
        String, Tick, RuleMsg, AlertEvent> {

    private static final Logger LOG = LoggerFactory.getLogger(RuleMatchFunction.class);
    private static final ObjectMapper MAPPER = new ObjectMapper();

    public static final MapStateDescriptor<String, RuleMsg> RULES_DESCRIPTOR =
            new MapStateDescriptor<>("rules", String.class, RuleMsg.class);

    private static final MapStateDescriptor<String, Long> LAST_TRIGGER_DESC =
            new MapStateDescriptor<>("lastTrigger", String.class, Long.class);
    private static final MapStateDescriptor<String, Boolean> ONCE_FIRED_DESC =
            new MapStateDescriptor<>("onceFired", String.class, Boolean.class);
    private static final MapStateDescriptor<String, Double> SPIKE_PRICE_DESC =
            new MapStateDescriptor<>("spikeRefPrice", String.class, Double.class);
    private static final MapStateDescriptor<String, Long> SPIKE_TS_DESC =
            new MapStateDescriptor<>("spikeRefTs", String.class, Long.class);

    /** 冷却状态：ruleId -> 上次触发时间（秒）。 */
    private transient MapState<String, Long> lastTrigger;
    /** 单次触发状态（once=true）：ruleId:version -> 是否已触发过（docs/14 P3-2）。 */
    private transient MapState<String, Boolean> onceFired;
    /** 脉冲窗口基准：ruleId -> 窗口起点价/时间。 */
    private transient MapState<String, Double> spikeRefPrice;
    private transient MapState<String, Long> spikeRefTs;

    /** symbol key -> 预解析规则列表（transient，Task 恢复后按广播状态重建）。 */
    private transient Map<String, List<IndexedRule>> bySymbol;
    private transient boolean indexDirty;

    private static final class IndexedRule {
        final RuleMsg rule;
        final JsonNode condition;
        final long expireAt;

        IndexedRule(RuleMsg rule, JsonNode condition, long expireAt) {
            this.rule = rule;
            this.condition = condition;
            this.expireAt = expireAt;
        }
    }

    @Override
    public void open(Configuration parameters) {
        lastTrigger = getRuntimeContext().getMapState(LAST_TRIGGER_DESC);
        onceFired = getRuntimeContext().getMapState(ONCE_FIRED_DESC);
        spikeRefPrice = getRuntimeContext().getMapState(SPIKE_PRICE_DESC);
        spikeRefTs = getRuntimeContext().getMapState(SPIKE_TS_DESC);
        bySymbol = new HashMap<>();
        indexDirty = true;
    }

    private void ensureIndex(ReadOnlyBroadcastState<String, RuleMsg> rules) throws Exception {
        if (!indexDirty && bySymbol != null) {
            return;
        }
        Map<String, List<IndexedRule>> next = new HashMap<>();
        for (Map.Entry<String, RuleMsg> e : rules.immutableEntries()) {
            RuleMsg rule = e.getValue();
            if (rule.getOp().equals("DELETE")) {
                continue;
            }
            JsonNode c;
            try {
                c = MAPPER.readTree(rule.getCondition());
            } catch (Exception ex) {
                LOG.warn("bad rule condition, ruleId={}", rule.getRuleId(), ex);
                continue;
            }
            String symKey = rule.getMarket() + ":" + rule.getSymbol();
            next.computeIfAbsent(symKey, k -> new ArrayList<>())
                    .add(new IndexedRule(rule, c, c.path("expire_at").asLong(0L)));
        }
        bySymbol = next;
        indexDirty = false;
    }

    @Override
    public void processElement(Tick tick, ReadOnlyContext ctx, Collector<AlertEvent> out) throws Exception {
        ReadOnlyBroadcastState<String, RuleMsg> rules = ctx.getBroadcastState(RULES_DESCRIPTOR);
        ensureIndex(rules);
        String symKey = tick.getMarket() + ":" + tick.getSymbol();
        List<IndexedRule> candidates = bySymbol.get(symKey);
        if (candidates == null || candidates.isEmpty()) {
            return;
        }
        for (IndexedRule indexed : candidates) {
            RuleMsg rule = indexed.rule;
            JsonNode c = indexed.condition;
            long ts = tick.getTimestampMs();
            String traceId = tick.getTraceId() == null ? "" : tick.getTraceId();
            if (!traceId.isEmpty()) {
                MDC.put("trace_id", traceId);
            }
            if (indexed.expireAt > 0 && ts > indexed.expireAt) {
                continue;
            }
            // 脉冲窗口规则（docs/10 §11.2 #7/#8）：窗口基准滚动，期满按方向比较
            if (rule.getType() == com.hqpush.contract.hqv1.RuleType.PCT_CHANGE
                    && c.path("window_sec").asInt(0) > 0) {
                String sk = rule.getRuleId();
                Double refP = spikeRefPrice.get(sk);
                Long refT = spikeRefTs.get(sk);
                if (refP == null) {
                    spikeRefPrice.put(sk, tick.getLastPrice());
                    spikeRefTs.put(sk, ts);
                    continue;
                }
                long winMs = c.path("window_sec").asLong(60) * 1000;
                if (ts - refT < winMs) {
                    continue; // 窗口未满
                }
                String dir = c.path("direction").asText("both");
                double th = c.path("threshold").asDouble();
                if (RuleConditions.spikeTriggered(dir, th, refP, tick.getLastPrice())) {
                    out.collect(AlertEvent.newBuilder()
                            .setEventId("r" + rule.getRuleId() + "-v" + rule.getVersion()
                                    + "-w" + ts / 1000)
                            .setRuleId(rule.getRuleId())
                            .setVersion(rule.getVersion())
                            .setMarket(rule.getMarket())
                            .setSymbol(rule.getSymbol())
                            .setTitle(rule.getSymbol() + ("down".equals(dir) ? " 快速跳水" : " 快速拉升"))
                            .setDetailJson(String.format(
                                    "{\"rule_type\":\"PCT_CHANGE\",\"spike\":true,\"direction\":\"%s\","
                                            + "\"window_sec\":%d,\"window_pct\":%.4f,\"ref\":%.2f,\"last\":%.2f}",
                                    dir, c.path("window_sec").asInt(60),
                                    (tick.getLastPrice() - refP) / refP * 100, refP, tick.getLastPrice()))
                            .setTriggerTs(ts)
                            .setTraceId(traceId)
                            .build());
                }
                spikeRefPrice.put(sk, tick.getLastPrice());
                spikeRefTs.put(sk, ts);
                continue;
            }
            String onceKey = rule.getRuleId() + ":" + rule.getVersion();
            boolean firedOnce = Boolean.TRUE.equals(onceFired.get(onceKey));
            if (!RuleConditions.withinOverlayLifecycle(c, ts, firedOnce)) {
                continue;
            }
            if (!matched(rule, c, tick)) {
                continue;
            }
            long nowSec = ts / 1000;
            long last = lastTrigger.contains(rule.getRuleId()) ? lastTrigger.get(rule.getRuleId()) : 0L;
            if (nowSec - last < rule.getCooldownSec()) {
                continue; // 冷却窗口内防抖
            }
            lastTrigger.put(rule.getRuleId(), nowSec);
            if (c.path("once").asBoolean(false)) {
                onceFired.put(onceKey, Boolean.TRUE);
            }
            out.collect(AlertEvent.newBuilder()
                    .setEventId("r" + rule.getRuleId() + "-v" + rule.getVersion()
                            + "-w" + ts / 1000)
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
        MDC.remove("trace_id");
    }

    @Override
    public void processBroadcastElement(RuleMsg rule, Context ctx, Collector<AlertEvent> out) throws Exception {
        BroadcastState<String, RuleMsg> rules = ctx.getBroadcastState(RULES_DESCRIPTOR);
        String ruleKey = String.valueOf(rule.getRuleId());
        if (rule.getOp().equals("DELETE")) {
            rules.remove(ruleKey);
            indexDirty = true;
            clearRuleState(ctx, rule.getRuleId());
            return;
        }
        // 版本单调递增校验：旧版本/同版本幂等丢弃
        RuleMsg cur = rules.get(ruleKey);
        if (cur == null || rule.getVersion() > cur.getVersion()) {
            rules.put(ruleKey, rule);
            indexDirty = true;
            clearRuleState(ctx, rule.getRuleId());
        }
    }

    /** 规则删除/版本切换：清理该规则在本 keyed operator 的所有状态（防长期运行状态膨胀）。 */
    private void clearRuleState(Context ctx, String ruleId) throws Exception {
        String prefix = ruleId + ":";
        ctx.applyToKeyedState(LAST_TRIGGER_DESC, (key, state) -> state.remove(ruleId));
        ctx.applyToKeyedState(SPIKE_PRICE_DESC, (key, state) -> state.remove(ruleId));
        ctx.applyToKeyedState(SPIKE_TS_DESC, (key, state) -> state.remove(ruleId));
        ctx.applyToKeyedState(ONCE_FIRED_DESC, (key, state) -> {
            List<String> stale = new ArrayList<>();
            for (String k : state.keys()) {
                if (k.startsWith(prefix)) {
                    stale.add(k);
                }
            }
            for (String k : stale) {
                state.remove(k);
            }
        });
    }

    /** 结构化条件匹配（condition JSON 与 docs/04 RuleMsg.condition 一致）；委托纯函数便于单测。 */
    private boolean matched(RuleMsg rule, JsonNode c, Tick tick) {
        try {
            return RuleConditions.match(rule, c, tick);
        } catch (Exception ex) {
            LOG.warn("bad rule condition, ruleId={}", rule.getRuleId(), ex);
            return false;
        }
    }

    private String detail(RuleMsg rule, Tick tick) {
        return String.format(
                "{\"rule_type\":\"%s\",\"last\":%f,\"pre_close\":%f,\"ts\":%d}",
                rule.getType(), tick.getLastPrice(), tick.getPreClose(), tick.getTimestampMs());
    }
}
