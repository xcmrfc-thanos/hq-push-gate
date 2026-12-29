package com.hqpush.flink.function;

import com.fasterxml.jackson.databind.JsonNode;
import com.hqpush.contract.hqv1.AlertEvent;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.RuleType;
import org.junit.jupiter.api.Test;

import java.util.List;

import static com.hqpush.flink.function.FlinkRuleTestHarness.MAPPER;
import static com.hqpush.flink.function.FlinkRuleTestHarness.BASE_TS;
import static com.hqpush.flink.function.FlinkRuleTestHarness.rule;
import static com.hqpush.flink.function.FlinkRuleTestHarness.runMiniCluster;
import static com.hqpush.flink.function.FlinkRuleTestHarness.tick;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * {@link RuleMatchFunction} 本地 MiniCluster 端到端行为与边界测试。
 *
 * <p>覆盖版本单调防复活、脉冲冷却与跨日重置、单次触发、过期拦截、Jackson 详情 JSON 与
 * {@code hq-rule-core} AST 指标/组合条件集成。</p>
 */
class RuleMatchMiniClusterTest {

    @Test
    void deletedRuleNotResurrectedByLateUpsert() throws Exception {
        String cond = "{\"threshold\":10}";
        List<AlertEvent> out = runMiniCluster(List.of(
                        rule("r-del", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0),
                        rule("r-del", 2, "DELETE", RuleType.PRICE_ABOVE, cond, 0),
                        rule("r-del", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0)),
                List.of(tick(BASE_TS, 11.0, 10.0)));
        assertTrue(out.isEmpty(), "已删除规则不得被迟到 UPSERT v1 复活");
    }

    @Test
    void lateOldDeleteDoesNotRemoveNewerRule() throws Exception {
        String cond = "{\"threshold\":10}";
        List<AlertEvent> out = runMiniCluster(List.of(
                        rule("r-ver", 2, "UPSERT", RuleType.PRICE_ABOVE, cond, 0),
                        rule("r-ver", 1, "DELETE", RuleType.PRICE_ABOVE, cond, 0)),
                List.of(tick(BASE_TS, 11.0, 10.0)));
        assertEquals(1, out.size(), "旧版本 DELETE v1 不应删除 v2 规则");
    }

    @Test
    void pulseRuleRespectsCooldown() throws Exception {
        String cond = "{\"threshold\":2,\"direction\":\"up\",\"window_sec\":30}";
        long t1 = BASE_TS + 15_000L;
        long t2 = t1 + 15_000L;
        List<AlertEvent> out = runMiniCluster(
                List.of(rule("r-pulse", 1, "UPSERT", RuleType.PCT_CHANGE, cond, 60)),
                List.of(
                        tick(BASE_TS, 10.0, 10.0),
                        tick(t1, 10.5, 10.0),
                        tick(t2, 11.1, 10.0)));
        assertEquals(1, out.size(), "window_sec 脉冲规则在冷却期内二次触发必须被拦截");
    }

    @Test
    void onceRuleTriggersOnlyOnce() throws Exception {
        String cond = "{\"threshold\":10,\"once\":true}";
        List<AlertEvent> out = runMiniCluster(
                List.of(rule("r-once", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0)),
                List.of(
                        tick(BASE_TS, 11.0, 10.0),
                        tick(BASE_TS + 1_000L, 11.5, 10.0)));
        assertEquals(1, out.size(), "once=true 规则连续 2 笔命中 Tick 仅触发 1 次");
    }

    @Test
    void expiredRuleDoesNotTrigger() throws Exception {
        String cond = "{\"threshold\":10,\"expire_at\":" + (BASE_TS - 1_000L) + "}";
        List<AlertEvent> out = runMiniCluster(
                List.of(rule("r-exp", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0)),
                List.of(tick(BASE_TS, 11.0, 10.0)));
        assertTrue(out.isEmpty(), "expire_at 已过期规则不得触发");
    }

    @Test
    void detailJsonContainsChangeRateAndValidJacksonEncoding() throws Exception {
        String cond = "{\"threshold\":10}";
        List<AlertEvent> out = runMiniCluster(
                List.of(rule("r-detail", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0)),
                List.of(tick(BASE_TS, 11.0, 10.0)));
        assertEquals(1, out.size());
        String detail = out.get(0).getDetailJson();
        JsonNode node = MAPPER.readTree(detail);
        assertNotNull(node);
        assertTrue(node.isObject(), "detailJson 必须是合法 JSON 对象");
        assertEquals("PRICE_ABOVE", node.path("rule_type").asText());
        assertTrue(Math.abs(node.path("changeRate").asDouble() - 10.0) < 1e-3,
                "changeRate 应为百分比浮点: " + detail);
        assertFalse(detail.contains("NaN"));
    }

    @Test
    void pulseBothDirectionDownUsesPlungeTitle() throws Exception {
        String cond = "{\"threshold\":2,\"direction\":\"both\",\"window_sec\":30}";
        List<AlertEvent> out = runMiniCluster(
                List.of(rule("r-both-down", 1, "UPSERT", RuleType.PCT_CHANGE, cond, 0)),
                List.of(
                        tick(BASE_TS, 10.0, 10.0),
                        tick(BASE_TS + 20_000L, 9.7, 10.0)));
        assertEquals(1, out.size());
        assertTrue(out.get(0).getTitle().contains("快速跳水"));
        assertFalse(out.get(0).getTitle().contains("快速拉升"));
        JsonNode detail = MAPPER.readTree(out.get(0).getDetailJson());
        assertEquals("both", detail.path("direction").asText());
        assertTrue(detail.path("spike").asBoolean());
        assertEquals(30, detail.path("window_sec").asInt());
    }

    @Test
    void slidingWindowCatchesCrossBoundarySpikeAndEvictsExpiredSamples() throws Exception {
        String cond = "{\"threshold\":2,\"direction\":\"up\",\"window_sec\":30}";
        // t=0s 10.0 -> t=20s 9.8 -> t=35s 10.05（t=0s 已过期驱逐，相对窗内 9.8 涨幅 +2.55% >= 2% 必须命中）
        List<AlertEvent> boundaryHits = runMiniCluster(
                List.of(rule("r-slide-boundary", 1, "UPSERT", RuleType.PCT_CHANGE, cond, 0)),
                List.of(
                        tick(BASE_TS, 10.0, 10.0),
                        tick(BASE_TS + 20_000L, 9.8, 10.0),
                        tick(BASE_TS + 35_000L, 10.05, 10.0)));
        assertEquals(1, boundaryHits.size(), "跨窗边界脉冲不得漏报");
        JsonNode detail = MAPPER.readTree(boundaryHits.get(0).getDetailJson());
        assertEquals(9.8, detail.path("ref").asDouble(), 1e-4);
        assertEquals(10.05, detail.path("last").asDouble(), 1e-4);

        // t=0s 10.0 -> t=31s 10.5（间隔 31s > 30s 窗口，过期样本已驱逐，不得误报）
        List<AlertEvent> expiredOut = runMiniCluster(
                List.of(rule("r-slide-expired", 1, "UPSERT", RuleType.PCT_CHANGE, cond, 0)),
                List.of(
                        tick(BASE_TS, 10.0, 10.0),
                        tick(BASE_TS + 31_000L, 10.5, 10.0)));
        assertTrue(expiredOut.isEmpty(), "超过 window_sec 的旧样本必须被驱逐不得误报");
    }

    @Test
    void pulseOvernightGapResetsBaselineNoFalseSpike() throws Exception {
        String cond = "{\"threshold\":2,\"direction\":\"both\",\"window_sec\":60}";
        List<AlertEvent> out = runMiniCluster(
                List.of(rule("r-overnight", 1, "UPSERT", RuleType.PCT_CHANGE, cond, 0)),
                List.of(
                        tick(BASE_TS, 10.0, 10.0),
                        tick(BASE_TS + 24 * 3600_000L, 10.5, 10.0)));
        assertTrue(out.isEmpty(), "跨午休/隔夜窗口必须重置基准，不得误报脉冲");
    }

    @Test
    void pulseZeroRefPriceNeverProducesNan() throws Exception {
        String cond = "{\"threshold\":2,\"direction\":\"both\",\"window_sec\":30}";
        List<AlertEvent> out = runMiniCluster(
                List.of(rule("r-zero-ref", 1, "UPSERT", RuleType.PCT_CHANGE, cond, 0)),
                List.of(
                        tick(BASE_TS, 0.0, 10.0),
                        tick(BASE_TS + 31_000L, 10.2, 10.0)));
        assertTrue(out.stream().noneMatch(e -> e.getDetailJson().contains("NaN")
                        || e.getDetailJson().contains("Infinity")),
                "refP<=0 时禁止输出 NaN/Infinity");
    }

    @Test
    void evaluatesRealtimeIndicatorsAndCompositeViaRuleCore() throws Exception {
        String comp = "{\"indicator\":\"COMPOSITE\",\"all\":["
                + "{\"type\":\"AMPLITUDE\",\"op\":\">\",\"value\":8},"
                + "{\"type\":\"LIMIT_UP\"},"
                + "{\"type\":\"AMOUNT_ABOVE\",\"threshold\":100000}]}";
        List<AlertEvent> out = runMiniCluster(
                List.of(rule("r-comp", 1, "UPSERT", Market.A_SHARE, "600519",
                        RuleType.INDICATOR, comp, 0)),
                List.of(tick(Market.A_SHARE, "600519", BASE_TS, 10.99, 10.0, 11.0, 10.0, 5000, 200_000)));
        assertEquals(1, out.size(), "组合指标（AMPLITUDE + LIMIT_UP + AMOUNT_ABOVE）应由 rule-core 正确求值");
    }

    @Test
    void rejectsLegacyAmplitudeThresholdAndDailyIndicatorSafely() throws Exception {
        List<AlertEvent> out = runMiniCluster(
                List.of(
                        rule("r-legacy-amp", 1, "UPSERT", RuleType.INDICATOR,
                                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"threshold\":5}", 0),
                        rule("r-daily-rsi", 1, "UPSERT", RuleType.INDICATOR,
                                "{\"indicator\":\"RSI\",\"op\":\">\",\"value\":70}", 0)),
                List.of(tick(Market.A_SHARE, "600519", BASE_TS, 10.9, 10.0, 11.0, 10.0, 5000, 200_000)));
        assertTrue(out.isEmpty(), "旧 AMPLITUDE threshold 字段与日频 RSI 规则必须被安全忽略");
    }

    @Test
    void zeroCooldownGeneratesUniqueEventIdsWithinSameSecond() throws Exception {
        String cond = "{\"threshold\":10}";
        List<AlertEvent> out = runMiniCluster(
                List.of(rule("r-uniq", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0)),
                List.of(
                        tick(BASE_TS + 100L, 11.0, 10.0),
                        tick(BASE_TS + 200L, 11.2, 10.0)));
        assertEquals(2, out.size());
        assertNotEquals(out.get(0).getEventId(), out.get(1).getEventId(),
                "cooldownSec=0 同秒多次触发必须生成唯一 eventId");
    }
}
