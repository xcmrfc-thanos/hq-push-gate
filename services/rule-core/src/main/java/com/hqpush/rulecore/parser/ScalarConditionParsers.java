package com.hqpush.rulecore.parser;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.hqpush.rulecore.policy.BoardLimitPolicy;
import com.hqpush.rulecore.spec.ConditionSpec;
import com.hqpush.rulecore.spec.PctChangeSpec;
import com.hqpush.rulecore.spec.PriceSpec;

import static com.hqpush.rulecore.parser.ConditionParser.OM;
import static com.hqpush.rulecore.parser.ConditionParser.fail;
import static com.hqpush.rulecore.parser.ConditionParser.textOrNull;

/** 价格与涨跌幅标量条件解析辅助器（与 {@link ConditionParser} 协同校验并构建不可变规约）。 */
final class ScalarConditionParsers {

    static final double MAX_PRICE = 1_000_000.0;
    static final double MAX_PCT = 100.0;
    static final double MAX_VOLUME = 1e12;
    static final double MAX_AMOUNT = 1e15;

    record ParsedNode(ConditionSpec spec, ObjectNode canonical) {}

    private ScalarConditionParsers() {}

    static ParsedNode priceAbove(JsonNode c) {
        double v = positiveDouble(c, "threshold", MAX_PRICE);
        return new ParsedNode(PriceSpec.above(v), OM.createObjectNode().put("threshold", v));
    }

    static ParsedNode priceBelow(JsonNode c) {
        double v = positiveDouble(c, "threshold", MAX_PRICE);
        return new ParsedNode(PriceSpec.below(v), OM.createObjectNode().put("threshold", v));
    }

    static ParsedNode priceRange(JsonNode c) {
        JsonNode lo = c.get("low");
        JsonNode hi = c.get("high");
        if (lo == null || hi == null || !lo.isNumber() || !hi.isNumber()
                || !Double.isFinite(lo.asDouble()) || !Double.isFinite(hi.asDouble())
                || lo.asDouble() <= 0 || hi.asDouble() > MAX_PRICE || lo.asDouble() >= hi.asDouble()) {
            fail("range must satisfy 0 < low < high <= " + MAX_PRICE);
        }
        double low = lo.asDouble();
        double high = hi.asDouble();
        return new ParsedNode(PriceSpec.range(low, high),
                OM.createObjectNode().put("low", low).put("high", high));
    }

    static ParsedNode pctChange(JsonNode c, BoardLimitPolicy policy) {
        JsonNode limit = c.get("limit");
        if (limit != null && !limit.isBoolean()) {
            fail("limit must be boolean");
        }
        boolean limitOn = limit != null && limit.asBoolean();
        JsonNode st = c.get("st");
        if (st != null && !st.isBoolean()) {
            fail("st must be boolean");
        }
        JsonNode t = c.get("threshold");
        if (t == null) {
            if (!limitOn) {
                fail("threshold must be non-zero with |threshold| <= " + (long) MAX_PCT);
            }
        } else if (!t.isNumber() || !Double.isFinite(t.asDouble())
                || t.asDouble() == 0 || Math.abs(t.asDouble()) > MAX_PCT) {
            fail("threshold must be non-zero with |threshold| <= " + (long) MAX_PCT);
        }
        Double threshold = t == null ? null : t.asDouble();
        String direction = textOrNull(c, "direction", "up", "down", "both");
        if (threshold != null && threshold < 0) {
            if ("up".equals(direction)) {
                fail("negative threshold conflicts with direction='up'");
            }
            direction = "down";
            threshold = -threshold;
        }
        if (limitOn && !"up".equals(direction) && !"down".equals(direction)) {
            fail("limit=true requires explicit direction 'up' or 'down'");
        }
        Integer windowSec = parseWindowSec(c.get("window_sec"));
        ObjectNode out = OM.createObjectNode();
        if (threshold != null) {
            out.put("threshold", threshold);
        }
        if (direction != null) {
            out.put("direction", direction);
        }
        if (limitOn) {
            out.put("limit", true);
            if (st != null) {
                out.put("st", st.asBoolean());
            }
        }
        if (windowSec != null) {
            out.put("window_sec", windowSec);
        }
        boolean stFlag = limitOn && st != null && st.asBoolean();
        return new ParsedNode(new PctChangeSpec(threshold, direction, limitOn, stFlag, windowSec, policy), out);
    }

    static double positiveDouble(JsonNode c, String field, double max) {
        JsonNode v = c.get(field);
        if (v == null || !v.isNumber() || !Double.isFinite(v.asDouble())
                || v.asDouble() <= 0 || v.asDouble() > max) {
            fail(field + " must be a number in (0, " + max + "]");
        }
        return v.asDouble();
    }

    private static Integer parseWindowSec(JsonNode ws) {
        if (ws == null) {
            return null;
        }
        if (!ws.isIntegralNumber() || ws.asInt() < 5 || ws.asInt() > 3600) {
            fail("window_sec must be an integer in 5..3600");
        }
        return ws.asInt();
    }
}
