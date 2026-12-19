// RuleConditions 单测：T0 规则纯函数（direction/limit/board/spike/volume）。
package com.hqpush.flink.function;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.RuleMsg;
import com.hqpush.contract.hqv1.Tick;
import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.*;

class RuleConditionsTest {

    private static final ObjectMapper M = new ObjectMapper();

    private static RuleMsg rule(String type, String condition) throws Exception {
        return RuleMsg.newBuilder()
                .setRuleId("01900000-0000-7000-8000-000000000001").setVersion(1).setOp("UPSERT")
                .setMarket(Market.A_SHARE).setSymbol("600000")
                .setType(com.hqpush.contract.hqv1.RuleType.valueOf(type))
                .setCondition(condition).setCooldownSec(60)
                .build();
    }

    private static Tick tick(String symbol, double pre, double last, double volume) {
        return tick(symbol, pre, last, volume, 0);
    }

    private static Tick tick(String symbol, double pre, double last, double volume, double amount) {
        return Tick.newBuilder()
                .setMarket(Market.A_SHARE).setSymbol(symbol).setExchange("SSE")
                .setTimestampMs(1788600000000L)
                .setLastPrice(last).setPreClose(pre).setVolume(volume).setAmount(amount)
                .build();
    }

    private static JsonNode cond(String json) throws Exception {
        return M.readTree(json);
    }

    @Test
    void priceAboveBelow() throws Exception {
        assertTrue(RuleConditions.match(rule("PRICE_ABOVE", "{\"threshold\":10}"),
                cond("{\"threshold\":10}"), tick("600000", 9, 10.5, 0)));
        assertFalse(RuleConditions.match(rule("PRICE_BELOW", "{\"threshold\":10}"),
                cond("{\"threshold\":10}"), tick("600000", 9, 10.5, 0)));
    }

    @Test
    void pctChangeDirection() throws Exception {
        // last=10.5, pre=10 → +5%
        Tick up = tick("600000", 10, 10.5, 0);
        Tick down = tick("600000", 10, 9.5, 0);
        assertTrue(RuleConditions.match(rule("PCT_CHANGE", "{\"threshold\":4,\"direction\":\"up\"}"),
                cond("{\"threshold\":4,\"direction\":\"up\"}"), up));
        assertFalse(RuleConditions.match(rule("PCT_CHANGE", "{\"threshold\":4,\"direction\":\"up\"}"),
                cond("{\"threshold\":4,\"direction\":\"up\"}"), down));
        assertTrue(RuleConditions.match(rule("PCT_CHANGE", "{\"threshold\":4,\"direction\":\"down\"}"),
                cond("{\"threshold\":4,\"direction\":\"down\"}"), down));
        // both：双向命中
        assertTrue(RuleConditions.match(rule("PCT_CHANGE", "{\"threshold\":4}"),
                cond("{\"threshold\":4}"), up));
        assertTrue(RuleConditions.match(rule("PCT_CHANGE", "{\"threshold\":4}"),
                cond("{\"threshold\":4}"), down));
    }

    @Test
    void limitBoardDerivation() throws Exception {
        // 创业板 300xxx → 板块幅度 20%，默认触发阈值 19.8
        RuleMsg cyb = rule("PCT_CHANGE", "{\"limit\":true,\"direction\":\"up\"}");
        assertTrue(RuleConditions.match(cyb, cond("{\"limit\":true,\"direction\":\"up\"}"),
                tick("300750", 10, 11.98, 0)));  // +19.8%
        assertFalse(RuleConditions.match(cyb, cond("{\"limit\":true,\"direction\":\"up\"}"),
                tick("300750", 10, 10.5, 0)));
        // 主板 600xxx → 10%，默认触发阈值 9.8
        RuleMsg main = rule("PCT_CHANGE", "{\"limit\":true,\"direction\":\"up\"}");
        assertTrue(RuleConditions.match(main, cond("{\"limit\":true,\"direction\":\"up\"}"),
                tick("600519", 10, 10.99, 0)));  // +9.9% ≥ 9.8
        assertFalse(RuleConditions.match(main, cond("{\"limit\":true,\"direction\":\"up\"}"),
                tick("600519", 10, 10.5, 0)));   // +5% < 9.8
    }

    @Test
    void volumeIndicator() throws Exception {
        assertTrue(RuleConditions.match(rule("INDICATOR", "{\"indicator\":\"VOLUME\",\"op\":\">\",\"value\":1000}"),
                cond("{\"indicator\":\"VOLUME\",\"op\":\">\",\"value\":1000}"), tick("600000", 10, 10.5, 2000)));
        assertFalse(RuleConditions.match(rule("INDICATOR", "{\"indicator\":\"VOLUME\",\"op\":\">\",\"value\":1000}"),
                cond("{\"indicator\":\"VOLUME\",\"op\":\">\",\"value\":1000}"), tick("600000", 10, 10.5, 500)));
        // 非 VOLUME 指标实时路径不支持
        assertFalse(RuleConditions.match(rule("INDICATOR", "{\"indicator\":\"RSI\",\"op\":\">\",\"value\":70}"),
                cond("{\"indicator\":\"RSI\",\"op\":\">\",\"value\":70}"), tick("600000", 10, 10.5, 5000)));
    }

    @Test
    void extendedIndicatorsAndCompositeRules() throws Exception {
        // VOLUME <、AMOUNT >、PCT_RANGE
        Tick t = tick("600000", 10, 10.4, 500, 2e8); // +4%
        assertTrue(RuleConditions.match(rule("INDICATOR", "{\"indicator\":\"VOLUME\",\"op\":\"<\",\"value\":1000}"),
                cond("{\"indicator\":\"VOLUME\",\"op\":\"<\",\"value\":1000}"), t));
        assertTrue(RuleConditions.match(rule("INDICATOR", "{\"indicator\":\"AMOUNT\",\"op\":\">\",\"value\":100000000}"),
                cond("{\"indicator\":\"AMOUNT\",\"op\":\">\",\"value\":100000000}"), t));
        assertTrue(RuleConditions.match(
                rule("INDICATOR", "{\"indicator\":\"PCT_RANGE\",\"low_pct\":2,\"high_pct\":5}"),
                cond("{\"indicator\":\"PCT_RANGE\",\"low_pct\":2,\"high_pct\":5}"), t));
        assertFalse(RuleConditions.match(
                rule("INDICATOR", "{\"indicator\":\"PCT_RANGE\",\"low_pct\":5,\"high_pct\":8}"),
                cond("{\"indicator\":\"PCT_RANGE\",\"low_pct\":5,\"high_pct\":8}"), t));

        // COMPOSITE all / nested any
        String compAll = "{\"indicator\":\"COMPOSITE\",\"all\":["
                + "{\"type\":\"PCT_CHANGE\",\"threshold\":3,\"direction\":\"up\"},"
                + "{\"type\":\"AMOUNT_ABOVE\",\"threshold\":100000000}]}";
        assertTrue(RuleConditions.match(rule("INDICATOR", compAll), cond(compAll), t));
        assertFalse(RuleConditions.match(rule("INDICATOR", compAll), cond(compAll),
                tick("600000", 10, 10.4, 500, 5e7)));

        String compNested = "{\"indicator\":\"COMPOSITE\",\"any\":["
                + "{\"type\":\"PRICE_BELOW\",\"threshold\":5},"
                + "{\"all\":[{\"type\":\"PRICE_ABOVE\",\"threshold\":10},{\"type\":\"VOLUME_BELOW\",\"threshold\":1000}]}]}";
        assertTrue(RuleConditions.match(rule("INDICATOR", compNested), cond(compNested), t));
    }

    @Test
    void spikeTriggeredDirections() {
        assertTrue(RuleConditions.spikeTriggered("both", 2, 10, 10.3));   // +3%
        assertTrue(RuleConditions.spikeTriggered("both", 2, 10, 9.7));    // -3%
        assertFalse(RuleConditions.spikeTriggered("up", 2, 10, 9.9));     // -1%
        assertTrue(RuleConditions.spikeTriggered("down", 2, 10, 9.7));    // -3%
        assertFalse(RuleConditions.spikeTriggered("any", 2, 0, 0));       // refPrice<=0
    }

    @Test
    void boardLimitPctMapping() {
        assertEquals(10, RuleConditions.boardLimitPct("600000"), 0.001);
        assertEquals(20, RuleConditions.boardLimitPct("300750"), 0.001);
        assertEquals(20, RuleConditions.boardLimitPct("688981"), 0.001);
        assertEquals(30, RuleConditions.boardLimitPct("830799"), 0.001);
    }

    @Test
    void overlayLifecycleOnceExpireAndSession() throws Exception {
        long morningTs = java.time.ZonedDateTime.of(
                2026, 12, 15, 10, 0, 0, 0, java.time.ZoneId.of("Asia/Shanghai")).toInstant().toEpochMilli();
        long closeTs = java.time.ZonedDateTime.of(
                2026, 12, 15, 14, 45, 0, 0, java.time.ZoneId.of("Asia/Shanghai")).toInstant().toEpochMilli();

        // once=true：未触发时放行，已触发过拦截
        assertTrue(RuleConditions.withinOverlayLifecycle(cond("{\"once\":true}"), morningTs, false));
        assertFalse(RuleConditions.withinOverlayLifecycle(cond("{\"once\":true}"), morningTs, true));

        // expire_at：过期后拦截
        assertTrue(RuleConditions.withinOverlayLifecycle(
                cond("{\"expire_at\":" + (morningTs + 1000) + "}"), morningTs, false));
        assertFalse(RuleConditions.withinOverlayLifecycle(
                cond("{\"expire_at\":" + (morningTs - 1000) + "}"), morningTs, false));

        // session：open 仅早盘放行，close 仅尾盘放行
        assertTrue(RuleConditions.withinOverlayLifecycle(cond("{\"session\":\"open\"}"), morningTs, false));
        assertFalse(RuleConditions.withinOverlayLifecycle(cond("{\"session\":\"open\"}"), closeTs, false));
        assertTrue(RuleConditions.withinOverlayLifecycle(cond("{\"session\":\"close\"}"), closeTs, false));
        assertFalse(RuleConditions.withinOverlayLifecycle(cond("{\"session\":\"close\"}"), morningTs, false));
    }
}
