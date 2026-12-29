package com.hqpush.rulecore;

import com.fasterxml.jackson.databind.JsonNode;

import java.util.Locale;

/**
 * 规则条件纯函数求值器（无框架与运行态依赖，供实时引擎与业务试算共享）。
 *
 * <p>覆盖 {@code PRICE_ABOVE}、{@code PRICE_BELOW}、{@code PRICE_RANGE}、{@code PCT_CHANGE}
 * （含 A 股板块涨跌停、ST 5%、0.01 元最小报价容差以及 {@code limit=true + direction="both"} 双向判定）、
 * {@code SPIKE}、{@code INDICATOR}（{@code VOLUME}/{@code AMOUNT}/{@code PCT_RANGE}/
 * {@code AMPLITUDE}/{@code LIMIT_UP}/{@code COMPOSITE}）以及 {@code once}/{@code session}/
 * {@code expire_at} 叠加生命周期校验。</p>
 */
public final class RuleConditionEvaluator {

    private static final double TICK_TOLERANCE = 0.01;
    private static final double DEFAULT_LIMIT_MARGIN = 0.2;
    private static final int MAX_GROUP_DEPTH = 2;
    private static final int MAX_GROUP_ITEMS = 10;

    private RuleConditionEvaluator() {}

    /**
     * 不可变行情快照。
     *
     * @param last       最新价
     * @param preClose   昨收价
     * @param high       当日最高价
     * @param low        当日最低价
     * @param volume     成交量
     * @param amount     成交额
     * @param tsMs       行情毫秒时间戳
     * @param hasHighLow 快照是否具备有效高低价；为 {@code false} 时振幅回退 {@code |last-preClose|/preClose*100}
     */
    public record QuoteSnapshot(
            double last,
            double preClose,
            double high,
            double low,
            double volume,
            double amount,
            long tsMs,
            boolean hasHighLow) {}

    /**
     * 带可读原因的求值结果（供规则试算与诊断展示）。
     *
     * @param matched 是否命中
     * @param reason  英文简洁判定说明
     */
    public record EvalResult(boolean matched, String reason) {}

    /**
     * 纯布尔求值入口（零字符串格式化，适合高频实时流路径）。
     *
     * @param ruleType  规则类型
     * @param condition 规范化条件 JSON 节点
     * @param market    市场代码（A_SHARE / HK / US / CRYPTO）
     * @param symbol    标的代码
     * @param snap      行情快照
     * @return 是否命中规则条件
     */
    public static boolean evaluate(
            String ruleType, JsonNode condition, String market, String symbol, QuoteSnapshot snap) {
        if (ruleType == null || condition == null || !condition.isObject() || snap == null) {
            return false;
        }
        return switch (ruleType.trim().toUpperCase(Locale.ROOT)) {
            case "PRICE_ABOVE" -> Double.isFinite(snap.last())
                    && snap.last() > condition.path("threshold").asDouble();
            case "PRICE_BELOW" -> Double.isFinite(snap.last())
                    && snap.last() < condition.path("threshold").asDouble();
            case "PRICE_RANGE" -> Double.isFinite(snap.last())
                    && snap.last() >= condition.path("low").asDouble()
                    && snap.last() <= condition.path("high").asDouble();
            case "PCT_CHANGE" -> matchPctChange(condition, market, symbol, snap);
            case "INDICATOR" -> matchIndicator(condition, market, symbol, snap);
            default -> false;
        };
    }

    /** 带可读说明的求值入口（供规则试算复用）。 */
    public static EvalResult evaluateWithReason(
            String ruleType, JsonNode condition, String market, String symbol, QuoteSnapshot snap) {
        if (ruleType == null || condition == null || !condition.isObject()) {
            return new EvalResult(false, "invalid rule or condition");
        }
        if (snap == null) {
            return new EvalResult(false, "no quote snapshot");
        }
        String rt = ruleType.trim().toUpperCase(Locale.ROOT);
        return switch (rt) {
            case "PRICE_ABOVE", "PRICE_BELOW", "PRICE_RANGE" -> evalPriceWithReason(rt, condition, snap);
            case "PCT_CHANGE" -> evalPctChangeWithReason(condition, market, symbol, snap);
            case "INDICATOR" -> evalIndicatorWithReason(condition, market, symbol, snap);
            default -> new EvalResult(false, "unsupported ruleType: " + rt);
        };
    }

    /**
     * 脉冲涨跌幅判定：按方向比较 {@code (last - refPrice) / refPrice * 100} 与阈值。
     *
     * @param direction    方向（up / down / both）
     * @param thresholdPct 正向幅值阈值（%）
     * @param refPrice     窗口基准价
     * @param last         最新价
     * @return 是否触发脉冲
     */
    public static boolean evaluateSpike(
            String direction, double thresholdPct, double refPrice, double last) {
        if (!Double.isFinite(refPrice) || !Double.isFinite(last) || refPrice <= 0) {
            return false;
        }
        double pct = (last - refPrice) / refPrice * 100.0;
        String dir = direction == null ? "both" : direction;
        return switch (dir) {
            case "up" -> pct >= thresholdPct;
            case "down" -> pct <= -thresholdPct;
            default -> Math.abs(pct) >= thresholdPct;
        };
    }

    /**
     * 使用条件 JSON 节点中的 {@code direction} 与 {@code threshold} 判定脉冲涨跌幅。
     *
     * @param condition 条件节点
     * @param refPrice  窗口基准价
     * @param last      最新价
     * @return 是否触发脉冲
     */
    public static boolean evaluateSpike(JsonNode condition, double refPrice, double last) {
        if (condition == null || !condition.isObject()) {
            return false;
        }
        return evaluateSpike(
                condition.path("direction").asText("both"),
                condition.path("threshold").asDouble(),
                refPrice,
                last);
    }

    /**
     * 按市场与代码段推导涨跌停幅度（仅 A_SHARE 生效，其余市场返回 0）。
     *
     * <p>规则：ST 5%，科创板（688/689）与创业板（300/301）20%，北交所（43/83/92）30%，其余主板 10%。</p>
     *
     * @param market 市场代码（空值默认 A_SHARE）
     * @param symbol 标的代码
     * @param st     是否 ST 标的
     * @return 板块涨跌停幅度（%）
     */
    public static double boardLimitPct(String market, String symbol, boolean st) {
        if (!isAShare(market)) {
            return 0.0;
        }
        if (st) {
            return 5.0;
        }
        if (symbol == null) {
            return 10.0;
        }
        String sym = symbol.trim();
        if (sym.startsWith("688") || sym.startsWith("689")
                || sym.startsWith("300") || sym.startsWith("301")) {
            return 20.0;
        }
        if (sym.startsWith("43") || sym.startsWith("83") || sym.startsWith("92")) {
            return 30.0;
        }
        return 10.0;
    }

    /**
     * 校验规则叠加生命周期（{@code once} / {@code expire_at} / {@code session}），默认市场 {@code A_SHARE}。
     *
     * @param condition            条件节点
     * @param tsMs                 行情毫秒时间戳
     * @param alreadyTriggeredOnce 单次触发规则是否已触发过
     * @return 是否在有效生命周期内
     */
    public static boolean withinLifecycle(
            JsonNode condition, long tsMs, boolean alreadyTriggeredOnce) {
        return withinLifecycle(condition, tsMs, alreadyTriggeredOnce, "A_SHARE");
    }

    /**
     * 按市场时区校验规则叠加生命周期（{@code once} / {@code expire_at} / {@code session}）。
     *
     * @param condition            条件节点
     * @param tsMs                 行情毫秒时间戳
     * @param alreadyTriggeredOnce 单次触发规则是否已触发过
     * @param market               市场代码
     * @return 是否在有效生命周期内
     */
    public static boolean withinLifecycle(
            JsonNode condition, long tsMs, boolean alreadyTriggeredOnce, String market) {
        if (condition == null || !condition.isObject()) {
            return true;
        }
        if (isOnceBlocked(condition, alreadyTriggeredOnce)) {
            return false;
        }
        if (isExpired(condition, tsMs)) {
            return false;
        }
        String session = condition.path("session").asText("all");
        return MarketCalendar.withinTradingSession(market, session, tsMs);
    }

    /**
     * 判断单次触发规则是否因已触发而被阻断。
     *
     * @param condition            条件节点
     * @param alreadyTriggeredOnce 是否已触发过
     * @return 是否应拦截
     */
    public static boolean isOnceBlocked(JsonNode condition, boolean alreadyTriggeredOnce) {
        return condition != null && condition.path("once").asBoolean(false) && alreadyTriggeredOnce;
    }

    /**
     * 判断规则在给定时间戳是否已超过 {@code expire_at}。
     *
     * @param condition 条件节点
     * @param tsMs      当前毫秒时间戳
     * @return 是否已过期
     */
    public static boolean isExpired(JsonNode condition, long tsMs) {
        if (condition == null) {
            return false;
        }
        long exp = condition.path("expire_at").asLong(0L);
        return exp > 0 && tsMs > exp;
    }

    private static boolean matchPctChange(
            JsonNode c, String market, String symbol, QuoteSnapshot snap) {
        if (!hasValidPriceAndPreClose(snap)) {
            return false;
        }
        String direction = c.path("direction").asText("both");
        if (c.path("limit").asBoolean(false)) {
            return matchBoardLimit(c, market, symbol, snap, direction);
        }
        double pct = calcPct(snap);
        double th = c.path("threshold").asDouble();
        return switch (direction) {
            case "up" -> pct >= th;
            case "down" -> pct <= -th;
            default -> Math.abs(pct) >= th;
        };
    }

    private static boolean matchBoardLimit(
            JsonNode c, String market, String symbol, QuoteSnapshot snap, String direction) {
        double limitPct = boardLimitPct(market, symbol, c.path("st").asBoolean(false));
        if (limitPct <= 0) {
            return false;
        }
        double th = resolveLimitThreshold(c, limitPct);
        boolean hitUp = snap.last() + TICK_TOLERANCE >= snap.preClose() * (1.0 + th / 100.0);
        boolean hitDown = snap.last() - TICK_TOLERANCE <= snap.preClose() * (1.0 - th / 100.0);
        return switch (direction) {
            case "up" -> hitUp;
            case "down" -> hitDown;
            default -> hitUp || hitDown;
        };
    }

    private static boolean matchIndicator(
            JsonNode c, String market, String symbol, QuoteSnapshot snap) {
        return switch (c.path("indicator").asText("")) {
            case "VOLUME" -> matchVolume(c, snap);
            case "AMOUNT" -> Double.isFinite(snap.amount())
                    && ">".equals(c.path("op").asText(""))
                    && snap.amount() > c.path("value").asDouble();
            case "PCT_RANGE" -> matchPctRange(c, snap);
            case "AMPLITUDE" -> matchAmplitude(c, snap);
            case "LIMIT_UP" -> matchLimitUp(c, market, symbol, snap);
            case "COMPOSITE" -> matchComposite(c, market, symbol, snap, 1);
            default -> false;
        };
    }

    private static boolean matchVolume(JsonNode c, QuoteSnapshot snap) {
        if (!Double.isFinite(snap.volume())) {
            return false;
        }
        String op = c.path("op").asText("");
        double val = c.path("value").asDouble();
        if (">".equals(op)) {
            return snap.volume() > val;
        }
        if ("<".equals(op)) {
            return snap.volume() < val;
        }
        return false;
    }

    private static boolean matchPctRange(JsonNode c, QuoteSnapshot snap) {
        if (!hasValidPriceAndPreClose(snap)) {
            return false;
        }
        double pct = calcPct(snap);
        double low = c.path("low_pct").asDouble();
        double high = c.path("high_pct").asDouble();
        if (pct < low || pct > high) {
            return false;
        }
        String dir = c.path("direction").asText("both");
        if ("up".equals(dir)) {
            return pct >= 0;
        }
        if ("down".equals(dir)) {
            return pct <= 0;
        }
        return true;
    }

    private static boolean matchAmplitude(JsonNode c, QuoteSnapshot snap) {
        if (!hasValidPriceAndPreClose(snap)) {
            return false;
        }
        JsonNode valNode = c.get("value");
        if (valNode == null || !valNode.isNumber() || !Double.isFinite(valNode.asDouble())) {
            return false;
        }
        double amplitude = calcAmplitude(snap);
        double target = valNode.asDouble();
        return switch (c.path("op").asText(">")) {
            case ">" -> amplitude > target;
            case ">=" -> amplitude >= target;
            case "<" -> amplitude < target;
            case "<=" -> amplitude <= target;
            default -> false;
        };
    }

    private static boolean matchLimitUp(
            JsonNode c, String market, String symbol, QuoteSnapshot snap) {
        if (!hasValidPriceAndPreClose(snap)) {
            return false;
        }
        double limitPct = boardLimitPct(market, symbol, c.path("st").asBoolean(false));
        if (limitPct <= 0) {
            return false;
        }
        double th = resolveLimitThreshold(c, limitPct);
        return snap.last() + TICK_TOLERANCE >= snap.preClose() * (1.0 + th / 100.0);
    }

    private static boolean matchComposite(
            JsonNode node, String market, String symbol, QuoteSnapshot snap, int depth) {
        if (depth > MAX_GROUP_DEPTH || node == null || !node.isObject()) {
            return false;
        }
        boolean hasAll = node.has("all") && node.get("all").isArray();
        boolean hasAny = node.has("any") && node.get("any").isArray();
        if (hasAll == hasAny) {
            return false;
        }
        JsonNode items = node.get(hasAll ? "all" : "any");
        if (items.isEmpty() || items.size() > MAX_GROUP_ITEMS) {
            return false;
        }
        for (JsonNode child : items) {
            boolean hit = (child.has("all") || child.has("any"))
                    ? matchComposite(child, market, symbol, snap, depth + 1)
                    : matchCompositeLeaf(child, market, symbol, snap);
            if (hasAll && !hit) {
                return false;
            }
            if (hasAny && hit) {
                return true;
            }
        }
        return hasAll;
    }

    private static boolean matchCompositeLeaf(
            JsonNode leaf, String market, String symbol, QuoteSnapshot snap) {
        return switch (leaf.path("type").asText("")) {
            case "PRICE_ABOVE" -> Double.isFinite(snap.last())
                    && snap.last() > leaf.path("threshold").asDouble();
            case "PRICE_BELOW" -> Double.isFinite(snap.last())
                    && snap.last() < leaf.path("threshold").asDouble();
            case "PRICE_RANGE" -> Double.isFinite(snap.last())
                    && snap.last() >= leaf.path("low").asDouble()
                    && snap.last() <= leaf.path("high").asDouble();
            case "PCT_CHANGE" -> matchPctChange(leaf, market, symbol, snap);
            case "VOLUME_ABOVE" -> Double.isFinite(snap.volume())
                    && snap.volume() > leaf.path("threshold").asDouble();
            case "VOLUME_BELOW" -> Double.isFinite(snap.volume())
                    && snap.volume() < leaf.path("threshold").asDouble();
            case "AMOUNT_ABOVE" -> Double.isFinite(snap.amount())
                    && snap.amount() > leaf.path("threshold").asDouble();
            case "PCT_RANGE" -> matchPctRange(leaf, snap);
            case "AMPLITUDE" -> matchAmplitude(leaf, snap);
            case "LIMIT_UP" -> matchLimitUp(leaf, market, symbol, snap);
            default -> false;
        };
    }

    private static EvalResult evalPriceWithReason(String rt, JsonNode c, QuoteSnapshot snap) {
        if (!Double.isFinite(snap.last())) {
            return new EvalResult(false, "missing snapshot field: last");
        }
        return switch (rt) {
            case "PRICE_ABOVE" -> {
                double th = c.path("threshold").asDouble();
                boolean hit = snap.last() > th;
                yield new EvalResult(hit, "last " + fmt(snap.last()) + (hit ? " > " : " <= ") + "threshold " + fmt(th));
            }
            case "PRICE_BELOW" -> {
                double th = c.path("threshold").asDouble();
                boolean hit = snap.last() < th;
                yield new EvalResult(hit, "last " + fmt(snap.last()) + (hit ? " < " : " >= ") + "threshold " + fmt(th));
            }
            default -> {
                double low = c.path("low").asDouble();
                double high = c.path("high").asDouble();
                boolean hit = snap.last() >= low && snap.last() <= high;
                yield new EvalResult(hit, "last " + fmt(snap.last()) + (hit ? " in [" : " outside [")
                        + fmt(low) + ", " + fmt(high) + "]");
            }
        };
    }

    private static EvalResult evalPctChangeWithReason(
            JsonNode c, String market, String symbol, QuoteSnapshot snap) {
        if (!hasValidPriceAndPreClose(snap)) {
            return new EvalResult(false, "missing snapshot field: preClose/last");
        }
        double pct = calcPct(snap);
        String dir = c.path("direction").asText("both");
        if (c.path("limit").asBoolean(false)) {
            if (!isAShare(market)) {
                return new EvalResult(false, "limit rule only applies to A_SHARE");
            }
            double limitPct = boardLimitPct(market, symbol, c.path("st").asBoolean(false));
            double th = resolveLimitThreshold(c, limitPct);
            boolean hit = matchBoardLimit(c, market, symbol, snap, dir);
            String desc = switch (dir) {
                case "up" -> "pct " + fmt(pct) + "% vs limit up " + fmt(th) + "%";
                case "down" -> "pct " + fmt(pct) + "% vs limit down -" + fmt(th) + "%";
                default -> "pct " + fmt(pct) + "% vs limit +/-" + fmt(th) + "%";
            };
            return new EvalResult(hit, desc);
        }
        double th = c.path("threshold").asDouble();
        boolean hit = matchPctChange(c, market, symbol, snap);
        String desc = switch (dir) {
            case "up" -> "pct " + fmt(pct) + (hit ? " >= " : " < ") + fmt(th) + "%";
            case "down" -> "pct " + fmt(pct) + (hit ? " <= " : " > ") + "-" + fmt(th) + "%";
            default -> "abs(pct) " + fmt(Math.abs(pct)) + (hit ? " >= " : " < ") + fmt(th) + "%";
        };
        return new EvalResult(hit, desc);
    }

    private static EvalResult evalIndicatorWithReason(
            JsonNode c, String market, String symbol, QuoteSnapshot snap) {
        String ind = c.path("indicator").asText("");
        return switch (ind) {
            case "VOLUME" -> {
                if (!Double.isFinite(snap.volume())) {
                    yield new EvalResult(false, "missing snapshot field: volume");
                }
                double val = c.path("value").asDouble();
                boolean gt = ">".equals(c.path("op").asText(""));
                boolean hit = matchVolume(c, snap);
                yield new EvalResult(hit, "volume " + fmt(snap.volume())
                        + (gt ? (hit ? " > " : " <= ") : (hit ? " < " : " >= ")) + fmt(val));
            }
            case "AMOUNT" -> {
                if (!Double.isFinite(snap.amount())) {
                    yield new EvalResult(false, "missing snapshot field: amount");
                }
                double val = c.path("value").asDouble();
                boolean hit = snap.amount() > val && ">".equals(c.path("op").asText(""));
                yield new EvalResult(hit, "amount " + fmt(snap.amount())
                        + (hit ? " > " : " <= ") + fmt(val));
            }
            case "PCT_RANGE" -> {
                if (!hasValidPriceAndPreClose(snap)) {
                    yield new EvalResult(false, "missing snapshot field: preClose/last");
                }
                double pct = calcPct(snap);
                boolean hit = matchPctRange(c, snap);
                yield new EvalResult(hit, "pct " + fmt(pct) + (hit ? " in [" : " outside [")
                        + fmt(c.path("low_pct").asDouble()) + ", " + fmt(c.path("high_pct").asDouble()) + "]");
            }
            case "AMPLITUDE" -> {
                if (!hasValidPriceAndPreClose(snap)) {
                    yield new EvalResult(false, "missing snapshot field: preClose/last");
                }
                JsonNode valNode = c.get("value");
                if (valNode == null || !valNode.isNumber() || !Double.isFinite(valNode.asDouble())) {
                    yield new EvalResult(false, "missing condition field: value");
                }
                double amp = calcAmplitude(snap);
                boolean hit = matchAmplitude(c, snap);
                yield new EvalResult(hit, "amplitude " + fmt(amp) + "% "
                        + c.path("op").asText(">") + " " + fmt(valNode.asDouble()) + "%");
            }
            case "LIMIT_UP" -> {
                if (!isAShare(market)) {
                    yield new EvalResult(false, "LIMIT_UP only applies to A_SHARE");
                }
                if (!hasValidPriceAndPreClose(snap)) {
                    yield new EvalResult(false, "missing snapshot field: preClose/last");
                }
                double limitPct = boardLimitPct(market, symbol, c.path("st").asBoolean(false));
                double th = resolveLimitThreshold(c, limitPct);
                boolean hit = matchLimitUp(c, market, symbol, snap);
                yield new EvalResult(hit, "pct " + fmt(calcPct(snap)) + "% vs limit_up " + fmt(th) + "%");
            }
            case "COMPOSITE" -> {
                boolean hit = matchComposite(c, market, symbol, snap, 1);
                yield new EvalResult(hit, hit ? "composite condition matched" : "composite condition not matched");
            }
            default -> new EvalResult(false, "unsupported indicator: " + ind);
        };
    }

    private static boolean isAShare(String market) {
        return market == null || market.isBlank()
                || "A_SHARE".equalsIgnoreCase(market.trim());
    }

    private static boolean hasValidPriceAndPreClose(QuoteSnapshot snap) {
        return Double.isFinite(snap.last())
                && Double.isFinite(snap.preClose())
                && snap.preClose() > 0;
    }

    private static double calcPct(QuoteSnapshot snap) {
        return (snap.last() - snap.preClose()) / snap.preClose() * 100.0;
    }

    private static double calcAmplitude(QuoteSnapshot snap) {
        if (snap.hasHighLow()
                && Double.isFinite(snap.high()) && Double.isFinite(snap.low())
                && snap.high() > 0 && snap.low() > 0 && snap.high() >= snap.low()) {
            return (snap.high() - snap.low()) / snap.preClose() * 100.0;
        }
        return Math.abs(snap.last() - snap.preClose()) / snap.preClose() * 100.0;
    }

    private static double resolveLimitThreshold(JsonNode c, double limitPct) {
        return c.has("threshold") && c.get("threshold").isNumber()
                ? c.get("threshold").asDouble()
                : limitPct - DEFAULT_LIMIT_MARGIN;
    }

    private static String fmt(double v) {
        if (!Double.isFinite(v)) {
            return String.valueOf(v);
        }
        if (v == Math.rint(v)) {
            return String.format(Locale.ROOT, "%.0f", v);
        }
        return String.format(Locale.ROOT, "%.4f", v)
                .replaceAll("0+$", "")
                .replaceAll("\\.$", "");
    }
}
