package com.hqpush.rulecore;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.rulecore.RuleConditionEvaluator.EvalResult;
import com.hqpush.rulecore.RuleConditionEvaluator.QuoteSnapshot;
import org.junit.jupiter.api.Test;

import java.time.Instant;
import java.time.ZoneId;
import java.time.ZonedDateTime;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * {@link RuleConditionEvaluator} 单元测试：覆盖全量规则类型、涨跌停容差/双向、组合树与生命周期。
 */
class RuleConditionEvaluatorTest {

    private static final ObjectMapper OM = new ObjectMapper();
    private static final long SAMPLE_TS = 1788600000000L;

    private static JsonNode json(String raw) throws Exception {
        return OM.readTree(raw);
    }

    private static QuoteSnapshot snap(double last, double preClose) {
        return new QuoteSnapshot(last, preClose, 0, 0, 0, 0, SAMPLE_TS, false);
    }

    private static QuoteSnapshot snapFull(
            double last, double preClose, double high, double low, double vol, double amt) {
        return new QuoteSnapshot(last, preClose, high, low, vol, amt, SAMPLE_TS, true);
    }

    @Test
    void priceRulesAndReasons() throws Exception {
        QuoteSnapshot s = snap(10.5, 10.0);
        assertTrue(RuleConditionEvaluator.evaluate("PRICE_ABOVE", json("{\"threshold\":10}"), "A_SHARE", "600000", s));
        assertFalse(RuleConditionEvaluator.evaluate("PRICE_BELOW", json("{\"threshold\":10}"), "A_SHARE", "600000", s));
        assertTrue(RuleConditionEvaluator.evaluate("PRICE_RANGE", json("{\"low\":10,\"high\":11}"), "A_SHARE", "600000", s));
        assertFalse(RuleConditionEvaluator.evaluate("PRICE_RANGE", json("{\"low\":11,\"high\":12}"), "A_SHARE", "600000", s));

        EvalResult res = RuleConditionEvaluator.evaluateWithReason(
                "PRICE_ABOVE", json("{\"threshold\":10}"), "A_SHARE", "600000", s);
        assertTrue(res.matched());
        assertTrue(res.reason().contains("10.5 > threshold 10"), res.reason());

        EvalResult missing = RuleConditionEvaluator.evaluateWithReason(
                "PRICE_ABOVE", json("{\"threshold\":10}"), "A_SHARE", "600000", snap(Double.NaN, 10.0));
        assertFalse(missing.matched());
        assertTrue(missing.reason().contains("missing"), missing.reason());
    }

    @Test
    void pctChangeDirections() throws Exception {
        QuoteSnapshot up = snap(10.5, 10.0);
        QuoteSnapshot down = snap(9.5, 10.0);
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", json("{\"threshold\":4,\"direction\":\"up\"}"), "A_SHARE", "600000", up));
        assertFalse(RuleConditionEvaluator.evaluate("PCT_CHANGE", json("{\"threshold\":4,\"direction\":\"up\"}"), "A_SHARE", "600000", down));
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", json("{\"threshold\":4,\"direction\":\"down\"}"), "A_SHARE", "600000", down));
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", json("{\"threshold\":4}"), "A_SHARE", "600000", up));
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", json("{\"threshold\":4}"), "A_SHARE", "600000", down));
        assertFalse(RuleConditionEvaluator.evaluate("PCT_CHANGE", json("{\"threshold\":4}"), "A_SHARE", "600000", snap(10.5, 0)));
    }

    @Test
    void pctChangeLimitBothStBoardAndTickTolerance() throws Exception {
        // limit=true + direction="both" 必须同时支持涨停与跌停
        JsonNode limitBoth = json("{\"limit\":true,\"direction\":\"both\"}");
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitBoth, "A_SHARE", "600519", snap(10.99, 10.0)));
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitBoth, "A_SHARE", "600519", snap(9.01, 10.0)));
        assertFalse(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitBoth, "A_SHARE", "600519", snap(10.5, 10.0)));

        // ST 5% 板块幅度（默认阈值 4.8%）
        JsonNode stUp = json("{\"limit\":true,\"direction\":\"up\",\"st\":true}");
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", stUp, "A_SHARE", "600000", snap(10.49, 10.0)));
        assertFalse(RuleConditionEvaluator.evaluate("PCT_CHANGE", stUp, "A_SHARE", "600000", snap(10.2, 10.0)));
        JsonNode stBoth = json("{\"limit\":true,\"direction\":\"both\",\"st\":true}");
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", stBoth, "A_SHARE", "600000", snap(9.51, 10.0)));

        // 创业板/科创板 20%，北交所 30%
        JsonNode limitUp = json("{\"limit\":true,\"direction\":\"up\"}");
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitUp, "A_SHARE", "300750", snap(11.98, 10.0)));
        assertFalse(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitUp, "A_SHARE", "300750", snap(11.5, 10.0)));
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitUp, "A_SHARE", "688981", snap(11.99, 10.0)));
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitUp, "A_SHARE", "830799", snap(12.99, 10.0)));
        assertEquals(5.0, RuleConditionEvaluator.boardLimitPct("A_SHARE", "600000", true));
        assertEquals(10.0, RuleConditionEvaluator.boardLimitPct("A_SHARE", "600000", false));
        assertEquals(20.0, RuleConditionEvaluator.boardLimitPct("A_SHARE", "300750", false));
        assertEquals(30.0, RuleConditionEvaluator.boardLimitPct("A_SHARE", "920001", false));
        assertEquals(0.0, RuleConditionEvaluator.boardLimitPct("US", "AAPL", false));

        // 0.01 元最小报价单位容差：1.94 涨停 2.13（+9.79%）、跌停 1.75（-9.79%）均应命中
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitUp, "A_SHARE", "600519", snap(2.13, 1.94)));
        assertFalse(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitUp, "A_SHARE", "600519", snap(2.10, 1.94)));
        JsonNode limitDown = json("{\"limit\":true,\"direction\":\"down\"}");
        assertTrue(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitDown, "A_SHARE", "600519", snap(1.75, 1.94)));
        assertFalse(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitDown, "A_SHARE", "600519", snap(1.78, 1.94)));

        // 非 A 股市场不触发涨跌停
        assertFalse(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitUp, "HK", "00700", snap(12.0, 10.0)));
        assertFalse(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitUp, "US", "AAPL", snap(12.0, 10.0)));
        assertFalse(RuleConditionEvaluator.evaluate("PCT_CHANGE", limitUp, "CRYPTO", "BTC-USDT", snap(12.0, 10.0)));
    }

    @Test
    void spikeEvaluation() throws Exception {
        assertTrue(RuleConditionEvaluator.evaluateSpike("both", 2.0, 10.0, 10.3));
        assertTrue(RuleConditionEvaluator.evaluateSpike("both", 2.0, 10.0, 9.7));
        assertFalse(RuleConditionEvaluator.evaluateSpike("up", 2.0, 10.0, 9.7));
        assertTrue(RuleConditionEvaluator.evaluateSpike("down", 2.0, 10.0, 9.7));
        assertFalse(RuleConditionEvaluator.evaluateSpike("both", 2.0, 0.0, 10.0));
        assertTrue(RuleConditionEvaluator.evaluateSpike(json("{\"threshold\":3,\"direction\":\"up\"}"), 10.0, 10.35));
    }

    @Test
    void indicatorVolumeAmountPctRangeAmplitudeAndLimitUp() throws Exception {
        QuoteSnapshot full = snapFull(10.4, 10.0, 10.6, 9.7, 2500, 2e8); // pct +4%, amp 9%
        assertTrue(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"VOLUME\",\"op\":\">\",\"value\":2000}"), "A_SHARE", "600000", full));
        assertTrue(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"VOLUME\",\"op\":\"<\",\"value\":3000}"), "A_SHARE", "600000", full));
        assertTrue(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"AMOUNT\",\"op\":\">\",\"value\":100000000}"), "A_SHARE", "600000", full));
        assertTrue(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"PCT_RANGE\",\"low_pct\":2,\"high_pct\":5,\"direction\":\"up\"}"), "A_SHARE", "600000", full));
        assertFalse(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"PCT_RANGE\",\"low_pct\":-5,\"high_pct\":5,\"direction\":\"down\"}"), "A_SHARE", "600000", full));

        // AMPLITUDE：有高低价时按 (high-low)/preClose*100 = 9%
        assertTrue(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":8.5}"), "A_SHARE", "600000", full));
        assertFalse(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":9.5}"), "A_SHARE", "600000", full));
        // AMPLITUDE：无高低价回退 |last-preClose|/preClose*100 = 4%
        QuoteSnapshot noHl = snap(10.4, 10.0);
        assertTrue(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":3.5}"), "A_SHARE", "600000", noHl));
        assertFalse(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":4.5}"), "A_SHARE", "600000", noHl));
        // AMPLITUDE：禁止 threshold 回退
        assertFalse(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"threshold\":1.0}"), "A_SHARE", "600000", full));

        // LIMIT_UP：主板/ST/低价容差/非 A 股
        assertTrue(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"LIMIT_UP\"}"), "A_SHARE", "600519", snap(10.99, 10.0)));
        assertTrue(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"LIMIT_UP\",\"st\":true}"), "A_SHARE", "600000", snap(10.49, 10.0)));
        assertTrue(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"LIMIT_UP\"}"), "A_SHARE", "600519", snap(2.13, 1.94)));
        assertFalse(RuleConditionEvaluator.evaluate("INDICATOR", json("{\"indicator\":\"LIMIT_UP\"}"), "HK", "00700", snap(12.0, 10.0)));
    }

    @Test
    void compositeNestedWithAmplitudeAndLimitUpLeaves() throws Exception {
        String comp = """
                {
                  "indicator": "COMPOSITE",
                  "all": [
                    {"type": "AMPLITUDE", "op": ">", "value": 8},
                    {
                      "any": [
                        {"type": "LIMIT_UP", "st": false},
                        {"type": "VOLUME_ABOVE", "threshold": 5000}
                      ]
                    }
                  ]
                }
                """;
        QuoteSnapshot hitViaLimit = snapFull(10.99, 10.0, 10.99, 10.1, 1000, 1e7);
        assertTrue(RuleConditionEvaluator.evaluate("INDICATOR", json(comp), "A_SHARE", "600519", hitViaLimit));

        QuoteSnapshot hitViaVol = snapFull(10.5, 10.0, 10.9, 10.0, 6000, 1e7);
        assertTrue(RuleConditionEvaluator.evaluate("INDICATOR", json(comp), "A_SHARE", "600519", hitViaVol));

        QuoteSnapshot missAmp = snapFull(10.99, 10.0, 10.99, 10.5, 6000, 1e7);
        assertFalse(RuleConditionEvaluator.evaluate("INDICATOR", json(comp), "A_SHARE", "600519", missAmp));

        // 超过最大深度 2 返回 false
        String depth3 = "{\"indicator\":\"COMPOSITE\",\"all\":[{\"any\":[{\"all\":[{\"type\":\"PRICE_ABOVE\",\"threshold\":1}]}]}]}";
        assertFalse(RuleConditionEvaluator.evaluate("INDICATOR", json(depth3), "A_SHARE", "600519", hitViaLimit));
    }

    @Test
    void lifecycleHelpersMatchFlinkSemantics() throws Exception {
        long morningCst = ZonedDateTime.of(2026, 12, 15, 10, 0, 0, 0, ZoneId.of("Asia/Shanghai"))
                .toInstant().toEpochMilli();
        long closeCst = ZonedDateTime.of(2026, 12, 15, 14, 30, 0, 0, ZoneId.of("Asia/Shanghai"))
                .toInstant().toEpochMilli();
        long saturday = Instant.parse("2026-12-19T12:00:00Z").toEpochMilli();

        assertTrue(RuleConditionEvaluator.withinLifecycle(json("{\"once\":true}"), morningCst, false));
        assertFalse(RuleConditionEvaluator.withinLifecycle(json("{\"once\":true}"), morningCst, true));
        assertTrue(RuleConditionEvaluator.isOnceBlocked(json("{\"once\":true}"), true));

        assertTrue(RuleConditionEvaluator.withinLifecycle(json("{\"expire_at\":" + (morningCst + 1000) + "}"), morningCst, false));
        assertFalse(RuleConditionEvaluator.withinLifecycle(json("{\"expire_at\":" + (morningCst - 1000) + "}"), morningCst, false));
        assertTrue(RuleConditionEvaluator.isExpired(json("{\"expire_at\":" + (morningCst - 1) + "}"), morningCst));

        assertTrue(RuleConditionEvaluator.withinLifecycle(json("{\"session\":\"open\"}"), morningCst, false, "A_SHARE"));
        assertFalse(RuleConditionEvaluator.withinLifecycle(json("{\"session\":\"open\"}"), closeCst, false, "A_SHARE"));
        assertTrue(RuleConditionEvaluator.withinLifecycle(json("{\"session\":\"close\"}"), closeCst, false, "A_SHARE"));
        assertFalse(RuleConditionEvaluator.withinLifecycle(json("{\"session\":\"open\"}"), saturday, false, "A_SHARE"));
        assertTrue(RuleConditionEvaluator.withinLifecycle(json("{\"session\":\"all\"}"), saturday, false, "A_SHARE"));
        assertTrue(RuleConditionEvaluator.withinLifecycle(json("{\"session\":\"open\"}"), saturday, false, "CRYPTO"));
    }
}
