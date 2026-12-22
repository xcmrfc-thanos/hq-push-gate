// RuleConditions T0 规则纯函数匹配（docs/10 §11.2，可单测、无 Flink 状态依赖）。
package com.hqpush.flink.function;

import com.fasterxml.jackson.databind.JsonNode;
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
            double limitPct = boardLimitPct(tick.getSymbol(), c.path("st").asBoolean(false));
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
            case "COMPOSITE":
                return matchComposite(c, tick, 1);
            default:
                return false;
        }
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
        if ("open".equals(session)) {
            return !t.isBefore(LocalTime.of(9, 25)) && !t.isAfter(LocalTime.of(11, 35));
        }
        if ("close".equals(session)) {
            return !t.isBefore(LocalTime.of(14, 30)) && !t.isAfter(LocalTime.of(15, 5));
        }
        return true;
    }
}
