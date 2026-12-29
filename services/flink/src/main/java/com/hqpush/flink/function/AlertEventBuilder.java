package com.hqpush.flink.function;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.hqpush.contract.hqv1.AlertEvent;
import com.hqpush.contract.hqv1.RuleMsg;
import com.hqpush.contract.hqv1.RuleType;
import com.hqpush.contract.hqv1.Tick;
import com.hqpush.rulecore.spec.QuoteSnapshot;

/**
 * {@link AlertEvent} 与 {@link QuoteSnapshot} 构造辅助器。
 *
 * <p>统一使用 Jackson {@link ObjectMapper} 编码 {@code detail_json}（防止字段注入或非法转义），
 * 并在无冷却（{@code cooldownSec <= 0}）场景下拼接毫秒时间戳与单调序号保证 {@code eventId} 唯一。</p>
 */
final class AlertEventBuilder {

    private static final ObjectMapper MAPPER = new ObjectMapper();

    private AlertEventBuilder() {
    }

    /** 将行情 {@link Tick} 转换为 {@code hq-rule-core} 不可变快照。 */
    static QuoteSnapshot toQuoteSnapshot(Tick tick, long ts) {
        double high = tick.getHigh();
        double low = tick.getLow();
        boolean hasHighLow = high > 0 && low > 0 && high >= low;
        return new QuoteSnapshot(
                tick.getLastPrice(),
                tick.getPreClose(),
                high,
                low,
                tick.getVolume(),
                tick.getAmount(),
                ts,
                hasHighLow);
    }

    /** 构造常规价格/指标告警事件。 */
    static AlertEvent standardAlert(
            RuleMsg rule, Tick tick, long ts, long nowSec, long seq, String traceId) {
        return AlertEvent.newBuilder()
                .setEventId(eventId(rule, ts, nowSec, seq))
                .setRuleId(rule.getRuleId())
                .setVersion(rule.getVersion())
                .setMarket(rule.getMarket())
                .setSymbol(rule.getSymbol())
                .setTitle(rule.getSymbol() + " 价格预警")
                .setDetailJson(detailJson(rule, tick))
                .setTriggerTs(ts)
                .setTraceId(traceId)
                .build();
    }

    /** 构造短时窗口脉冲告警事件。 */
    static AlertEvent spikeAlert(
            RuleMsg rule, String dir, int windowSec, double refPrice, double lastPrice,
            long ts, long nowSec, long seq, String traceId) {
        double windowPct = (lastPrice - refPrice) / refPrice * 100.0;
        boolean falling = windowPct < 0 && !"up".equals(dir);
        return AlertEvent.newBuilder()
                .setEventId(eventId(rule, ts, nowSec, seq))
                .setRuleId(rule.getRuleId())
                .setVersion(rule.getVersion())
                .setMarket(rule.getMarket())
                .setSymbol(rule.getSymbol())
                .setTitle(rule.getSymbol() + ("down".equals(dir) || falling ? " 快速跳水" : " 快速拉升"))
                .setDetailJson(spikeDetailJson(dir, windowSec, windowPct, refPrice, lastPrice, ts))
                .setTriggerTs(ts)
                .setTraceId(traceId)
                .build();
    }

    private static String eventId(RuleMsg rule, long tsMs, long nowSec, long seq) {
        String base = "r" + rule.getRuleId() + "-v" + rule.getVersion() + "-w";
        return rule.getCooldownSec() > 0 ? base + nowSec : base + tsMs + "-" + seq;
    }

    private static double round4(double v) {
        return Double.isFinite(v) ? Math.round(v * 10_000.0) / 10_000.0 : 0.0;
    }

    private static String spikeDetailJson(
            String dir, int windowSec, double windowPct, double refPrice, double lastPrice, long ts) {
        ObjectNode node = MAPPER.createObjectNode();
        node.put("rule_type", RuleType.PCT_CHANGE.name());
        node.put("spike", true);
        node.put("direction", dir);
        node.put("window_sec", windowSec);
        double pct = round4(windowPct);
        node.put("window_pct", pct);
        node.put("changeRate", pct);
        node.put("ref", round4(refPrice));
        node.put("last", round4(lastPrice));
        node.put("ts", ts);
        return node.toString();
    }

    private static String detailJson(RuleMsg rule, Tick tick) {
        double preClose = tick.getPreClose();
        double last = tick.getLastPrice();
        double changeRate = preClose > 0 ? (last - preClose) / preClose * 100.0 : 0.0;
        ObjectNode node = MAPPER.createObjectNode();
        node.put("rule_type", rule.getType().name());
        node.put("last", round4(last));
        node.put("pre_close", round4(preClose));
        node.put("changeRate", round4(changeRate));
        node.put("ts", tick.getTimestampMs());
        return node.toString();
    }
}
