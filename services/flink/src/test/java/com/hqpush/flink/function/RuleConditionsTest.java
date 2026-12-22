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
        return tick(symbol, Market.A_SHARE, pre, last, volume, amount);
    }

    private static Tick tick(String symbol, Market market, double pre, double last,
                             double volume, double amount) {
        return Tick.newBuilder()
                .setMarket(market).setSymbol(symbol).setExchange("SSE")
                .setTimestampMs(1788600000000L)
                .setLastPrice(last).setPreClose(pre).setVolume(volume).setAmount(amount)
                .build();
    }

    private static long at(String zone, int hour, int minute) {
        return java.time.ZonedDateTime.of(2026, 12, 15, hour, minute, 0, 0,
                java.time.ZoneId.of(zone)).toInstant().toEpochMilli();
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

    @Test
    void stLimitAndLowPriceTolerance() throws Exception {
        assertEquals(5, RuleConditions.boardLimitPct("600000", true), 0.001);
        assertEquals(10, RuleConditions.boardLimitPct("600000", false), 0.001);

        // 低价股涨停价取整：1.94 * 1.10 = 2.134 -> 交易所涨停价 2.13（+9.79% < 9.8%），
        // 0.01 元取整容差后应命中涨停预警。
        String limitUp = "{\"limit\":true,\"direction\":\"up\"}";
        assertTrue(RuleConditions.match(rule("PCT_CHANGE", limitUp), cond(limitUp),
                tick("600519", 1.94, 2.13, 0)));
        assertFalse(RuleConditions.match(rule("PCT_CHANGE", limitUp), cond(limitUp),
                tick("600519", 1.94, 2.10, 0)));

        // ST 5% 板块幅度：默认阈值 4.8%，未触及阈值不触发
        String stUp = "{\"limit\":true,\"direction\":\"up\",\"st\":true}";
        assertTrue(RuleConditions.match(rule("PCT_CHANGE", stUp), cond(stUp),
                tick("600000", 1.94, 2.03, 0)));
        assertFalse(RuleConditions.match(rule("PCT_CHANGE", stUp), cond(stUp),
                tick("600000", 1.94, 1.99, 0)));
    }

    @Test
    void overlayLifecycleWeekendAndMarketTimezone() throws Exception {
        // 2026-12-19（周六）12:00 UTC：A_SHARE/HK 20:00、US 07:00 均为周六
        long saturday = java.time.Instant.parse("2026-12-19T12:00:00Z").toEpochMilli();
        // 显式 open/close session：非 CRYPTO 市场周末拒绝
        assertFalse(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"open\"}"), saturday, false, "A_SHARE"));
        assertFalse(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"open\"}"), saturday, false, "HK"));
        assertFalse(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"close\"}"), saturday, false, "US"));
        // session=all：支持周末压测/模拟，各市场均放行
        assertTrue(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"all\"}"), saturday, false, "A_SHARE"));
        assertTrue(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"all\"}"), saturday, false, "HK"));
        assertTrue(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"all\"}"), saturday, false, "US"));
        assertTrue(RuleConditions.withinOverlayLifecycle(
                cond("{}"), saturday, false, "A_SHARE"));
        // CRYPTO 恒开市
        assertTrue(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"open\"}"), saturday, false, "CRYPTO"));

        // 2026-12-15 周二 10:00 纽约 = 上海 23:00：US open 放行，A_SHARE open 拒绝
        long nyOpen = java.time.ZonedDateTime.of(2026, 12, 15, 10, 0, 0, 0,
                java.time.ZoneId.of("America/New_York")).toInstant().toEpochMilli();
        assertTrue(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"open\"}"), nyOpen, false, "US"));
        assertFalse(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"open\"}"), nyOpen, false, "A_SHARE"));
        long hkOpen = java.time.ZonedDateTime.of(2026, 12, 15, 10, 0, 0, 0,
                java.time.ZoneId.of("Asia/Hong_Kong")).toInstant().toEpochMilli();
        assertTrue(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"open\"}"), hkOpen, false, "HK"));
    }

    @Test
    void tradingSessionPerMarket() throws Exception {
        // A_SHARE：09:25-11:35 / 13:00-15:05
        String cst = "Asia/Shanghai";
        assertTrue(RuleConditions.withinTradingSession("A_SHARE", at(cst, 9, 25)));
        assertFalse(RuleConditions.withinTradingSession("A_SHARE", at(cst, 12, 0)));
        assertTrue(RuleConditions.withinTradingSession("A_SHARE", at(cst, 13, 0)));
        assertFalse(RuleConditions.withinTradingSession("A_SHARE", at(cst, 15, 6)));

        // HK：09:20-12:00 / 13:00-16:05
        String hkt = "Asia/Hong_Kong";
        assertTrue(RuleConditions.withinTradingSession("HK", at(hkt, 9, 20)));
        assertFalse(RuleConditions.withinTradingSession("HK", at(hkt, 12, 30)));
        assertTrue(RuleConditions.withinTradingSession("HK", at(hkt, 16, 0)));
        assertFalse(RuleConditions.withinTradingSession("HK", at(hkt, 16, 6)));

        // US：09:30-16:00 ET
        String ny = "America/New_York";
        assertFalse(RuleConditions.withinTradingSession("US", at(ny, 9, 29)));
        assertTrue(RuleConditions.withinTradingSession("US", at(ny, 9, 30)));
        assertTrue(RuleConditions.withinTradingSession("US", at(ny, 16, 0)));
        assertFalse(RuleConditions.withinTradingSession("US", at(ny, 16, 1)));

        // CRYPTO 7×24（含周末）
        long saturday = java.time.Instant.parse("2026-12-19T03:00:00Z").toEpochMilli();
        assertTrue(RuleConditions.withinTradingSession("CRYPTO", saturday));
        assertFalse(RuleConditions.withinTradingSession("HK", saturday));

        // open/close 叠加按市场时段判定：HK 尾盘 15:30 为 close 而非 open
        long hkClose = at(hkt, 15, 30);
        assertTrue(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"close\"}"), hkClose, false, "HK"));
        assertFalse(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"open\"}"), hkClose, false, "HK"));
        // A_SHARE 午休 12:30 open/close 均不命中
        long cstLunch = at(cst, 12, 30);
        assertFalse(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"open\"}"), cstLunch, false, "A_SHARE"));
        assertFalse(RuleConditions.withinOverlayLifecycle(
                cond("{\"session\":\"close\"}"), cstLunch, false, "A_SHARE"));
    }

    @Test
    void boardLimitOnlyAppliesToAShare() throws Exception {
        String limitUp = "{\"limit\":true,\"direction\":\"up\"}";
        // 港股 +20% 无涨跌停机制，不应命中
        assertFalse(RuleConditions.match(rule("PCT_CHANGE", limitUp), cond(limitUp),
                tick("00700", Market.HK, 10, 12.0, 0, 0)));
        // 美股 +20% 同样不适用
        assertFalse(RuleConditions.match(rule("PCT_CHANGE", limitUp), cond(limitUp),
                tick("AAPL", Market.US, 10, 12.0, 0, 0)));
        // 加密货币 +20% 同样不适用
        assertFalse(RuleConditions.match(rule("PCT_CHANGE", limitUp), cond(limitUp),
                tick("BTC-USDT", Market.CRYPTO, 10, 12.0, 0, 0)));
        // A_SHARE 仍按板块幅度生效
        assertTrue(RuleConditions.match(rule("PCT_CHANGE", limitUp), cond(limitUp),
                tick("600519", Market.A_SHARE, 10, 10.99, 0, 0)));
        assertEquals(0, RuleConditions.boardLimitPct(Market.HK, "00700", false), 0.001);
        assertEquals(10, RuleConditions.boardLimitPct(Market.A_SHARE, "600519", false), 0.001);
    }

    private static Tick tickHl(String symbol, Market market, double pre, double last,
                               double high, double low) {
        return Tick.newBuilder()
                .setMarket(market).setSymbol(symbol).setExchange("SSE")
                .setTimestampMs(1788600000000L)
                .setLastPrice(last).setPreClose(pre).setHigh(high).setLow(low)
                .setVolume(1000).setAmount(10000)
                .build();
    }

    @Test
    void amplitudeIndicatorFromHighLowAndFallback() throws Exception {
        // high-low 振幅：(10.5-9.6)/10*100 = 9%
        String amp = "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":8}";
        assertTrue(RuleConditions.match(rule("INDICATOR", amp), cond(amp),
                tickHl("600000", Market.A_SHARE, 10, 10.2, 10.5, 9.6)));
        assertFalse(RuleConditions.match(rule("INDICATOR", amp), cond(amp),
                tickHl("600000", Market.A_SHARE, 10, 10.2, 10.3, 9.9)));
        // op < / <= / >= 支持
        String ampLt = "{\"indicator\":\"AMPLITUDE\",\"op\":\"<\",\"value\":5}";
        assertTrue(RuleConditions.match(rule("INDICATOR", ampLt), cond(ampLt),
                tickHl("600000", Market.A_SHARE, 10, 10.2, 10.3, 9.9)));
        String ampGe = "{\"indicator\":\"AMPLITUDE\",\"op\":\">=\",\"value\":9}";
        assertTrue(RuleConditions.match(rule("INDICATOR", ampGe), cond(ampGe),
                tickHl("600000", Market.A_SHARE, 10, 10.2, 10.5, 9.6)));
        // 高低价缺失（0）时回退 |last-pre|/pre*100：|10.4-10|/10=4%
        String fallback = "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":3}";
        assertTrue(RuleConditions.match(rule("INDICATOR", fallback), cond(fallback),
                tick("600000", 10, 10.4, 500)));
        assertFalse(RuleConditions.match(rule("INDICATOR", "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":5}"),
                cond("{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":5}"),
                tick("600000", 10, 10.4, 500)));
        // preClose<=0 不计算振幅
        assertFalse(RuleConditions.match(rule("INDICATOR", fallback), cond(fallback),
                tick("600000", 0, 10.4, 500)));
        // COMPOSITE 叶子同样支持 AMPLITUDE
        String comp = "{\"indicator\":\"COMPOSITE\",\"all\":["
                + "{\"type\":\"AMPLITUDE\",\"op\":\">\",\"value\":8},"
                + "{\"type\":\"PRICE_ABOVE\",\"threshold\":10}]}";
        assertTrue(RuleConditions.match(rule("INDICATOR", comp), cond(comp),
                tickHl("600000", Market.A_SHARE, 10, 10.2, 10.5, 9.6)));
    }

    @Test
    void explicitLimitUpByBoardAndMarket() throws Exception {
        String limitUp = "{\"indicator\":\"LIMIT_UP\"}";
        // 主板 10%：默认阈值 9.8%，+9.9% 命中，+5% 不命中
        assertTrue(RuleConditions.match(rule("INDICATOR", limitUp), cond(limitUp),
                tick("600519", 10, 10.99, 0)));
        assertFalse(RuleConditions.match(rule("INDICATOR", limitUp), cond(limitUp),
                tick("600519", 10, 10.5, 0)));
        // 创业板/科创板 20%
        assertTrue(RuleConditions.match(rule("INDICATOR", limitUp), cond(limitUp),
                tick("300750", 10, 11.99, 0)));
        assertFalse(RuleConditions.match(rule("INDICATOR", limitUp), cond(limitUp),
                tick("300750", 10, 11.5, 0)));
        assertTrue(RuleConditions.match(rule("INDICATOR", limitUp), cond(limitUp),
                tick("688981", 10, 11.99, 0)));
        // 北交所 30%
        assertTrue(RuleConditions.match(rule("INDICATOR", limitUp), cond(limitUp),
                tick("830799", 10, 12.99, 0)));
        assertFalse(RuleConditions.match(rule("INDICATOR", limitUp), cond(limitUp),
                tick("830799", 10, 12.5, 0)));
        // ST 5%
        String stLimitUp = "{\"indicator\":\"LIMIT_UP\",\"st\":true}";
        assertTrue(RuleConditions.match(rule("INDICATOR", stLimitUp), cond(stLimitUp),
                tick("600000", 10, 10.49, 0)));
        assertFalse(RuleConditions.match(rule("INDICATOR", stLimitUp), cond(stLimitUp),
                tick("600000", 10, 10.2, 0)));
        // 低价股 0.01 元最小报价单位容差
        assertTrue(RuleConditions.match(rule("INDICATOR", limitUp), cond(limitUp),
                tick("600519", 1.94, 2.13, 0)));
        // 非 A 股市场无涨跌停机制
        assertFalse(RuleConditions.match(rule("INDICATOR", limitUp), cond(limitUp),
                tick("00700", Market.HK, 10, 11.5, 0, 0)));
        assertFalse(RuleConditions.match(rule("INDICATOR", limitUp), cond(limitUp),
                tick("AAPL", Market.US, 10, 11.5, 0, 0)));
        assertFalse(RuleConditions.match(rule("INDICATOR", limitUp), cond(limitUp),
                tick("BTC-USDT", Market.CRYPTO, 10, 11.5, 0, 0)));
        // preClose<=0 不命中
        assertFalse(RuleConditions.match(rule("INDICATOR", limitUp), cond(limitUp),
                tick("600519", 0, 10.99, 0)));
    }
}
