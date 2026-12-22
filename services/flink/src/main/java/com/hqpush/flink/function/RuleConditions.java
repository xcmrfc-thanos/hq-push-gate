// RuleConditions T0 规则纯函数匹配（docs/10 §11.2，可单测、无 Flink 状态依赖）。
package com.hqpush.flink.function;

import com.fasterxml.jackson.databind.JsonNode;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.RuleMsg;
import com.hqpush.contract.hqv1.Tick;

import java.time.DayOfWeek;
import java.time.Instant;
import java.time.LocalTime;
import java.time.ZoneId;
import java.time.ZonedDateTime;

/**
 * 结构化条件匹配（condition JSON 与 docs/04 RuleMsg.condition 一致）。
 *
 * T0 + P1-2 实时规则扩展（docs/10 §11.2 / docs/14 P1-2）：
 * - PCT_CHANGE 增加 direction（up/down/both，默认 both）与 limit（涨跌停预警，
 *   板块幅度按代码段推导：主板 10 / 创业板科创板 20 / 北交所 30，触发阈值默认 板块幅度-0.2）；
 * - INDICATOR 实时子集：VOLUME（> / <）、AMOUNT（>）、PCT_RANGE（low_pct~high_pct）、
 *   AMPLITUDE（基于 tick 高低价振幅，缺失高低价时回退昨收价振幅）、
 *   LIMIT_UP（显式涨停判定，复用板块幅度：主板 10% / 创业板科创板 20% / 北交所 30% / ST 5%）、
 *   COMPOSITE（all/any 递归组合树，最大深度 2）；
 * - INDICATOR 其余日频子类型（MA/新高/连涨/RSI 等）属 T1/P2 日频评估引擎，实时路径显式返回 false。
 */
public final class RuleConditions {

    private RuleConditions() {}

    /** 匹配入口；condition 非法时返回 false（含错误日志由调用方输出）。 */
    public static boolean match(RuleMsg rule, JsonNode c, Tick tick) {
        switch (rule.getType()) {
            case PRICE_ABOVE:
                return tick.getLastPrice() > c.path("threshold").asDouble();
            case PRICE_BELOW:
                return tick.getLastPrice() < c.path("threshold").asDouble();
            case PRICE_RANGE: {
                double low = c.path("low").asDouble();
                double high = c.path("high").asDouble();
                return tick.getLastPrice() >= low && tick.getLastPrice() <= high;
            }
            case PCT_CHANGE:
                return matchPctChange(c, tick);
            case INDICATOR:
                return matchIndicator(c, tick);
            default:
                return false;
        }
    }

    /** 涨跌幅：direction（up/down/both）+ limit（涨跌停预警，阈值默认 板块幅度-0.2）。 */
    static boolean matchPctChange(JsonNode c, Tick tick) {
        if (tick.getPreClose() <= 0) {
            return false;
        }
        double pct = (tick.getLastPrice() - tick.getPreClose()) / tick.getPreClose() * 100;
        String direction = c.path("direction").asText("both");
        if (c.path("limit").asBoolean(false)) {
            // 涨跌停机制仅 A 股存在：港/美/加密货币市场不适用板块涨跌停推导
            if (tick.getMarket() != Market.A_SHARE) {
                return false;
            }
            double limitPct = boardLimitPct(tick.getMarket(), tick.getSymbol(),
                    c.path("st").asBoolean(false));
            double defaultTh = limitPct - 0.2;
            double th = c.has("threshold") && c.get("threshold").isNumber()
                    ? c.get("threshold").asDouble() : defaultTh;
            // 0.01 元最小报价单位容差：低价股涨停价按交易所四舍五入（如 1.94 -> 2.13）后
            // 涨幅可能略低于阈值，直接按价格比较并允许 0.01 元取整误差，避免漏报。
            if ("down".equals(c.path("direction").asText("up"))) {
                return tick.getLastPrice() - 0.01 <= tick.getPreClose() * (1 - th / 100.0);
            }
            return tick.getLastPrice() + 0.01 >= tick.getPreClose() * (1 + th / 100.0);
        }
        double th = c.path("threshold").asDouble();
        switch (direction) {
            case "up":
                return pct >= th;
            case "down":
                return pct <= -th;
            default:
                return Math.abs(pct) >= th;
        }
    }

    /** 涨跌停幅度按代码段：ST 5%，科创板/创业板 20%，北交所 30%，其余主板 10%。 */
    static double boardLimitPct(String symbol) {
        return boardLimitPct(symbol, false);
    }

    static double boardLimitPct(String symbol, boolean st) {
        return boardLimitPct(Market.A_SHARE, symbol, st);
    }

    /** 按市场与代码段推导涨跌停幅度：仅 A_SHARE 生效，其余市场返回 0（无涨跌停）。 */
    static double boardLimitPct(Market market, String symbol, boolean st) {
        if (market != null && market != Market.A_SHARE) {
            return 0;
        }
        if (symbol == null) {
            return 10;
        }
        if (st) {
            return 5;
        }
        if (symbol.startsWith("688") || symbol.startsWith("689")) {
            return 20;
        }
        if (symbol.startsWith("300") || symbol.startsWith("301")) {
            return 20;
        }
        if (symbol.startsWith("43") || symbol.startsWith("83") || symbol.startsWith("92")) {
            return 30;
        }
        return 10;
    }

    /** INDICATOR 实时子集：VOLUME(> / <)、AMOUNT(>)、PCT_RANGE、COMPOSITE(all/any)。 */
    static boolean matchIndicator(JsonNode c, Tick tick) {
        String ind = c.path("indicator").asText("");
        switch (ind) {
            case "VOLUME": {
                String op = c.path("op").asText("");
                double val = c.path("value").asDouble();
                if (">".equals(op)) {
                    return tick.getVolume() > val;
                }
                if ("<".equals(op)) {
                    return tick.getVolume() < val;
                }
                return false;
            }
            case "AMOUNT":
                return ">".equals(c.path("op").asText("")) && tick.getAmount() > c.path("value").asDouble();
            case "PCT_RANGE":
                return matchPctRange(c, tick);
            case "AMPLITUDE":
                return matchAmplitude(c, tick);
            case "LIMIT_UP":
                return matchLimitUp(c, tick);
            case "COMPOSITE":
                return matchComposite(c, tick, 1);
            default:
                return false;
        }
    }

    /**
     * 价格振幅（%）：优先使用 tick.high/low 计算 (high-low)/preClose*100；
     * 若高低价缺失（<=0 或 high<low）则回退 |last-preClose|/preClose*100。
     * 支持 op 为 > / >= / < / <=（默认 >），阈值取 value（兼容 threshold）。
     */
    static boolean matchAmplitude(JsonNode c, Tick tick) {
        if (tick.getPreClose() <= 0) {
            return false;
        }
        double high = tick.getHigh();
        double low = tick.getLow();
        double amplitude;
        if (high > 0 && low > 0 && high >= low) {
            amplitude = (high - low) / tick.getPreClose() * 100.0;
        } else {
            amplitude = Math.abs(tick.getLastPrice() - tick.getPreClose())
                    / tick.getPreClose() * 100.0;
        }
        double value = c.has("value") && c.get("value").isNumber()
                ? c.get("value").asDouble() : c.path("threshold").asDouble();
        switch (c.path("op").asText(">")) {
            case ">":
                return amplitude > value;
            case ">=":
                return amplitude >= value;
            case "<":
                return amplitude < value;
            case "<=":
                return amplitude <= value;
            default:
                return false;
        }
    }

    /**
     * 显式涨停判定：仅 A 股生效，复用板块涨跌停幅度（主板 10% / 创业板科创板 20% /
     * 北交所 30% / ST 5%），默认阈值=板块幅度-0.2，并按 0.01 元最小报价单位容差。
     */
    static boolean matchLimitUp(JsonNode c, Tick tick) {
        if (tick.getPreClose() <= 0) {
            return false;
        }
        double limitPct = boardLimitPct(tick.getMarket(), tick.getSymbol(),
                c.path("st").asBoolean(false));
        if (limitPct <= 0) {
            return false;
        }
        double defaultTh = limitPct - 0.2;
        double th = c.has("threshold") && c.get("threshold").isNumber()
                ? c.get("threshold").asDouble() : defaultTh;
        return tick.getLastPrice() + 0.01 >= tick.getPreClose() * (1 + th / 100.0);
    }

    /** 涨跌幅区间：preClose > 0，low_pct <= pct <= high_pct，可选 direction 约束。 */
    static boolean matchPctRange(JsonNode c, Tick tick) {
        if (tick.getPreClose() <= 0) {
            return false;
        }
        double pct = (tick.getLastPrice() - tick.getPreClose()) / tick.getPreClose() * 100;
        double low = c.path("low_pct").asDouble();
        double high = c.path("high_pct").asDouble();
        if (pct < low || pct > high) {
            return false;
        }
        String direction = c.path("direction").asText("both");
        if ("up".equals(direction)) {
            return pct >= 0;
        }
        if ("down".equals(direction)) {
            return pct <= 0;
        }
        return true;
    }

    /** 组合条件递归匹配（all/any，最大深度 2；与 ai-query schema v2 语义对齐）。 */
    static boolean matchComposite(JsonNode node, Tick tick, int depth) {
        if (depth > 2 || node == null || !node.isObject()) {
            return false;
        }
        boolean hasAll = node.has("all") && node.get("all").isArray();
        boolean hasAny = node.has("any") && node.get("any").isArray();
        if (hasAll == hasAny) {
            return false;
        }
        JsonNode items = hasAll ? node.get("all") : node.get("any");
        if (items.isEmpty()) {
            return false;
        }
        for (JsonNode child : items) {
            boolean hit = (child.has("all") || child.has("any"))
                    ? matchComposite(child, tick, depth + 1)
                    : matchCompositeLeaf(child, tick);
            if (hasAll && !hit) {
                return false;
            }
            if (hasAny && hit) {
                return true;
            }
        }
        return hasAll;
    }

    private static boolean matchCompositeLeaf(JsonNode leaf, Tick tick) {
        switch (leaf.path("type").asText("")) {
            case "PRICE_ABOVE":
                return tick.getLastPrice() > leaf.path("threshold").asDouble();
            case "PRICE_BELOW":
                return tick.getLastPrice() < leaf.path("threshold").asDouble();
            case "PRICE_RANGE": {
                double low = leaf.path("low").asDouble();
                double high = leaf.path("high").asDouble();
                return tick.getLastPrice() >= low && tick.getLastPrice() <= high;
            }
            case "PCT_CHANGE":
                return matchPctChange(leaf, tick);
            case "VOLUME_ABOVE":
                return tick.getVolume() > leaf.path("threshold").asDouble();
            case "VOLUME_BELOW":
                return tick.getVolume() < leaf.path("threshold").asDouble();
            case "AMOUNT_ABOVE":
                return tick.getAmount() > leaf.path("threshold").asDouble();
            case "PCT_RANGE":
                return matchPctRange(leaf, tick);
            case "AMPLITUDE":
                return matchAmplitude(leaf, tick);
            case "LIMIT_UP":
                return matchLimitUp(leaf, tick);
            default:
                return false;
        }
    }

    /** 窗口脉冲：窗口期满时按方向比较 (last-ref)/ref*100 与阈值。 */
    public static boolean spikeTriggered(
            String direction, double thresholdPct, double refPrice, double last) {
        if (refPrice <= 0) {
            return false;
        }
        double pct = (last - refPrice) / refPrice * 100;
        switch (direction) {
            case "up":
                return pct >= thresholdPct;
            case "down":
                return pct <= -thresholdPct;
            default:
                return Math.abs(pct) >= thresholdPct;
        }
    }

    private static final ZoneId CST = ZoneId.of("Asia/Shanghai");
    private static final ZoneId HKT = ZoneId.of("Asia/Hong_Kong");
    private static final ZoneId NY = ZoneId.of("America/New_York");

    private static ZoneId zoneOf(String market) {
        if (market == null) {
            return CST;
        }
        switch (market.trim().toUpperCase(java.util.Locale.ROOT)) {
            case "HK":
                return HKT;
            case "US":
                return NY;
            case "CRYPTO":
                return null; // 恒开市
            default:
                return CST; // A_SHARE
        }
    }

    /**
     * 按市场校验是否处于交易时段：
     * A_SHARE 09:25-11:35 / 13:00-15:05（Asia/Shanghai）；
     * HK 09:20-12:00 / 13:00-16:05（Asia/Hong_Kong）；
     * US 09:30-16:00 ET（America/New_York）；
     * CRYPTO 7×24。
     */
    public static boolean withinTradingSession(String market, long tsMs) {
        ZoneId zone = zoneOf(market);
        if (zone == null) {
            return true; // CRYPTO 7×24
        }
        ZonedDateTime zdt = Instant.ofEpochMilli(tsMs).atZone(zone);
        DayOfWeek dow = zdt.getDayOfWeek();
        if (dow == DayOfWeek.SATURDAY || dow == DayOfWeek.SUNDAY) {
            return false;
        }
        LocalTime t = zdt.toLocalTime();
        String m = market == null ? "A_SHARE" : market.trim().toUpperCase(java.util.Locale.ROOT);
        switch (m) {
            case "HK":
                return inTimeRange(t, 9, 20, 12, 0) || inTimeRange(t, 13, 0, 16, 5);
            case "US":
                return inTimeRange(t, 9, 30, 16, 0);
            case "CRYPTO":
                return true;
            default:
                return inTimeRange(t, 9, 25, 11, 35) || inTimeRange(t, 13, 0, 15, 5);
        }
    }

    private static boolean inTimeRange(LocalTime t, int sh, int sm, int eh, int em) {
        return !t.isBefore(LocalTime.of(sh, sm)) && !t.isAfter(LocalTime.of(eh, em));
    }

    /** 公共叠加生命周期校验（docs/10 §11.0 & docs/14 P3-2）：once / expire_at / session(open|close|all)。 */
    public static boolean withinOverlayLifecycle(JsonNode c, long tsMs, boolean alreadyTriggeredOnce) {
        return withinOverlayLifecycle(c, tsMs, alreadyTriggeredOnce, "A_SHARE");
    }

    /**
     * 按市场时区的叠加生命周期校验：CRYPTO 恒开市；其余市场仅在显式 open/close session
     * 时于周末拒绝（SATURDAY/SUNDAY false），session=all（默认）周末放行以支持压测/模拟。
     * A_SHARE=Asia/Shanghai、HK=Asia/Hong_Kong、US=America/New_York。
     */
    public static boolean withinOverlayLifecycle(
            JsonNode c, long tsMs, boolean alreadyTriggeredOnce, String market) {
        if (c == null || !c.isObject()) {
            return true;
        }
        if (c.path("once").asBoolean(false) && alreadyTriggeredOnce) {
            return false;
        }
        long exp = c.path("expire_at").asLong(0L);
        if (exp > 0 && tsMs > exp) {
            return false;
        }
        ZoneId zone = zoneOf(market);
        if (zone == null) {
            return true; // CRYPTO 恒开市
        }
        ZonedDateTime zdt = Instant.ofEpochMilli(tsMs).atZone(zone);
        String session = c.path("session").asText("all");
        DayOfWeek dow = zdt.getDayOfWeek();
        if (!"all".equals(session) && (dow == DayOfWeek.SATURDAY || dow == DayOfWeek.SUNDAY)) {
            return false;
        }
        LocalTime t = zdt.toLocalTime();
        String m = market == null ? "A_SHARE" : market.trim().toUpperCase(java.util.Locale.ROOT);
        if ("open".equals(session)) {
            switch (m) {
                case "HK":
                    return inTimeRange(t, 9, 20, 12, 0);
                case "US":
                    return inTimeRange(t, 9, 30, 16, 0);
                case "CRYPTO":
                    return true;
                default:
                    return inTimeRange(t, 9, 25, 11, 35);
            }
        }
        if ("close".equals(session)) {
            switch (m) {
                case "HK":
                    return inTimeRange(t, 13, 0, 16, 5);
                case "US":
                    return inTimeRange(t, 9, 30, 16, 0);
                case "CRYPTO":
                    return true;
                default:
                    return inTimeRange(t, 13, 0, 15, 5);
            }
        }
        return true;
    }
}
