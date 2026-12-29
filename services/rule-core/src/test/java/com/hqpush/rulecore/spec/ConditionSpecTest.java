package com.hqpush.rulecore.spec;

import org.junit.jupiter.api.Test;

import java.time.Instant;
import java.time.ZoneId;
import java.time.ZonedDateTime;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * 规约 AST（{@link PriceSpec} / {@link PctChangeSpec} / {@link SpikeSpec} /
 * {@link IndicatorSpec} / {@link CompositeSpec} / {@link LifecyclePolicy}）单元测试。
 */
class ConditionSpecTest {

    private static final long SAMPLE_TS = 1788600000000L;

    private static QuoteSnapshot snap(double last, double preClose) {
        return new QuoteSnapshot(last, preClose, 0, 0, 0, 0, SAMPLE_TS, false);
    }

    private static QuoteSnapshot snapFull(
            double last, double preClose, double high, double low, double vol, double amt) {
        return new QuoteSnapshot(last, preClose, high, low, vol, amt, SAMPLE_TS, true);
    }

    @Test
    void priceSpecEvaluationAndMissingField() {
        QuoteSnapshot s = snap(10.5, 10.0);
        assertTrue(PriceSpec.above(10.0).matches(s));
        assertFalse(PriceSpec.below(10.0).matches(s));
        assertTrue(PriceSpec.range(10.0, 11.0).matches(s));
        assertFalse(PriceSpec.range(11.0, 12.0).matches(s));

        EvalResult res = PriceSpec.above(10.0).evaluate(s);
        assertTrue(res.matched());
        assertTrue(res.reason().contains("10.5 > threshold 10"), res.reason());

        EvalResult missing = PriceSpec.above(10.0).evaluate(snap(Double.NaN, 10.0));
        assertFalse(missing.matched());
        assertTrue(missing.reason().contains("missing"), missing.reason());
    }

    @Test
    void pctChangeSpecDirectionsLimitBothStAndTickTolerance() {
        PctChangeSpec up = new PctChangeSpec(4.0, "up", false, false, null);
        assertTrue(up.matches(snap(10.5, 10.0)));
        assertFalse(up.matches(snap(9.5, 10.0)));

        // limit=true + direction="both" 同时覆盖涨停与跌停
        PctChangeSpec limitBoth = new PctChangeSpec(null, "both", true, false, null);
        assertTrue(limitBoth.matches(snap(10.99, 10.0), "A_SHARE", "600519"));
        assertTrue(limitBoth.matches(snap(9.01, 10.0), "A_SHARE", "600519"));
        assertFalse(limitBoth.matches(snap(10.5, 10.0), "A_SHARE", "600519"));

        // ST 5% 双向 + 0.01 元最小报价容差
        PctChangeSpec stBoth = new PctChangeSpec(null, "both", true, true, null);
        assertTrue(stBoth.matches(snap(10.49, 10.0), "A_SHARE", "600000"));
        assertTrue(stBoth.matches(snap(9.51, 10.0), "A_SHARE", "600000"));
        assertFalse(stBoth.matches(snap(10.2, 10.0), "A_SHARE", "600000"));

        // 创业板 20% + 低价股 0.01 元容差 + 非 A 股返回 false
        PctChangeSpec limitUp = new PctChangeSpec(null, "up", true, false, null);
        assertTrue(limitUp.matches(snap(11.98, 10.0), "A_SHARE", "300750"));
        assertTrue(limitUp.matches(snap(2.13, 1.94), "A_SHARE", "600519"));
        assertFalse(limitUp.matches(snap(2.10, 1.94), "A_SHARE", "600519"));
        assertFalse(limitUp.matches(snap(12.0, 10.0), "HK", "00700"));
        assertFalse(limitUp.evaluate(snap(12.0, 10.0), "US", "AAPL").matched());
    }

    @Test
    void spikeSpecEvaluation() {
        SpikeSpec both = new SpikeSpec("both", 2.0);
        assertTrue(both.matches(10.0, 10.3));
        assertTrue(both.matches(10.0, 9.7));
        assertFalse(both.matches(0.0, 10.0));

        SpikeSpec bound = new SpikeSpec("up", 3.0).withRefPrice(10.0);
        assertTrue(bound.matches(snap(10.35, 9.9)));
        assertFalse(bound.matches(snap(9.6, 9.9)));
        assertTrue(bound.evaluate(snap(10.35, 9.9)).reason().contains("spike pct"), "reason present");
    }

    @Test
    void indicatorSpecAllVariantsAndAmplitudeFallback() {
        QuoteSnapshot full = snapFull(10.4, 10.0, 10.6, 9.7, 2500, 2e8); // +4%, amp 9%
        assertTrue(IndicatorSpec.volume(">", 2000).matches(full));
        assertTrue(IndicatorSpec.volume("<", 3000).matches(full));
        assertTrue(IndicatorSpec.amount(1e8).matches(full));
        assertTrue(IndicatorSpec.pctRange(2, 5, "up").matches(full));
        assertFalse(IndicatorSpec.pctRange(-5, 5, "down").matches(full));

        assertTrue(IndicatorSpec.amplitude(">", 8.5).matches(full));
        assertFalse(IndicatorSpec.amplitude(">", 9.5).matches(full));
        // !hasHighLow 回退 |last-preClose|/preClose*100 = 4%
        assertTrue(IndicatorSpec.amplitude(">", 3.5).matches(snap(10.4, 10.0)));
        assertFalse(IndicatorSpec.amplitude(">", 4.5).matches(snap(10.4, 10.0)));

        // LIMIT_UP
        assertTrue(IndicatorSpec.limitUp(null, false).matches(snap(10.99, 10.0), "A_SHARE", "600519"));
        assertTrue(IndicatorSpec.limitUp(null, true).matches(snap(10.49, 10.0), "A_SHARE", "600000"));
        assertTrue(IndicatorSpec.limitUp(null, false).matches(snap(2.13, 1.94), "A_SHARE", "600519"));
        assertFalse(IndicatorSpec.limitUp(null, false).matches(snap(12.0, 10.0), "HK", "00700"));
    }

    @Test
    void compositeSpecNestedAllAnyWithAmplitudeAndLimitUp() {
        CompositeSpec tree = CompositeSpec.all(List.of(
                IndicatorSpec.amplitude(">", 8.0),
                CompositeSpec.any(List.of(
                        IndicatorSpec.limitUp(null, false),
                        IndicatorSpec.volume(">", 5000)))));

        assertTrue(tree.matches(snapFull(10.99, 10.0, 10.99, 10.1, 1000, 1e7), "A_SHARE", "600519"));
        assertTrue(tree.matches(snapFull(10.5, 10.0, 10.9, 10.0, 6000, 1e7), "A_SHARE", "600519"));
        assertFalse(tree.matches(snapFull(10.99, 10.0, 10.99, 10.5, 6000, 1e7), "A_SHARE", "600519"));
    }

    @Test
    void lifecyclePolicyOnceExpireAndSession() {
        long morningCst = ZonedDateTime.of(2026, 12, 15, 10, 0, 0, 0, ZoneId.of("Asia/Shanghai"))
                .toInstant().toEpochMilli();
        long closeCst = ZonedDateTime.of(2026, 12, 15, 14, 30, 0, 0, ZoneId.of("Asia/Shanghai"))
                .toInstant().toEpochMilli();
        long saturday = Instant.parse("2026-12-19T12:00:00Z").toEpochMilli();

        LifecyclePolicy oncePolicy = new LifecyclePolicy(true, "open", morningCst + 60_000L);
        assertTrue(oncePolicy.isActive(morningCst, false, "A_SHARE"));
        assertFalse(oncePolicy.isActive(morningCst, true, "A_SHARE"));
        assertFalse(oncePolicy.isActive(morningCst + 60_001L, false, "A_SHARE"));
        assertFalse(oncePolicy.isActive(closeCst, false, "A_SHARE"));
        assertFalse(oncePolicy.isActive(saturday, false, "A_SHARE"));
        assertTrue(oncePolicy.isActive(morningCst, false, "CRYPTO"));

        assertTrue(LifecyclePolicy.NONE.isActive(saturday, true, "A_SHARE"));
    }
}
