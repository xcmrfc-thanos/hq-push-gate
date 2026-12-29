package com.hqpush.rulecore.parser;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.hqpush.rulecore.parser.ScalarConditionParsers.ParsedNode;
import com.hqpush.rulecore.policy.BoardLimitPolicy;
import com.hqpush.rulecore.spec.IndicatorSpec;

import static com.hqpush.rulecore.parser.ConditionParser.OM;
import static com.hqpush.rulecore.parser.ConditionParser.fail;
import static com.hqpush.rulecore.parser.ConditionParser.textOrNull;
import static com.hqpush.rulecore.parser.ScalarConditionParsers.MAX_AMOUNT;
import static com.hqpush.rulecore.parser.ScalarConditionParsers.MAX_PCT;
import static com.hqpush.rulecore.parser.ScalarConditionParsers.MAX_VOLUME;
import static com.hqpush.rulecore.parser.ScalarConditionParsers.positiveDouble;

/** 实时指标条件解析辅助器（VOLUME / AMOUNT / PCT_RANGE / AMPLITUDE / LIMIT_UP）。 */
final class IndicatorConditionParsers {

    private IndicatorConditionParsers() {}

    static ParsedNode volumeIndicator(JsonNode c) {
        String op = c.path("op").asText("");
        if (!">".equals(op) && !"<".equals(op)) {
            fail("VOLUME only supports op '>' or '<'");
        }
        double v = positiveDouble(c, "value", MAX_VOLUME);
        ObjectNode out = OM.createObjectNode().put("indicator", "VOLUME").put("op", op).put("value", v);
        return new ParsedNode(IndicatorSpec.volume(op, v), out);
    }

    static ParsedNode amountIndicator(JsonNode c) {
        if (!">".equals(c.path("op").asText(""))) {
            fail("AMOUNT only supports op '>'");
        }
        double v = positiveDouble(c, "value", MAX_AMOUNT);
        ObjectNode out = OM.createObjectNode().put("indicator", "AMOUNT").put("op", ">").put("value", v);
        return new ParsedNode(IndicatorSpec.amount(v), out);
    }

    static ParsedNode pctRangeIndicator(JsonNode c) {
        ParsedNode fields = pctRangeFields(c);
        ObjectNode out = OM.createObjectNode().put("indicator", "PCT_RANGE");
        out.setAll(fields.canonical());
        return new ParsedNode(fields.spec(), out);
    }

    static ParsedNode pctRangeFields(JsonNode c) {
        JsonNode lo = c.get("low_pct");
        JsonNode hi = c.get("high_pct");
        if (lo == null || hi == null || !lo.isNumber() || !hi.isNumber()
                || !Double.isFinite(lo.asDouble()) || !Double.isFinite(hi.asDouble())
                || lo.asDouble() < -MAX_PCT || hi.asDouble() > MAX_PCT
                || lo.asDouble() >= hi.asDouble()) {
            fail("pct_range must satisfy -100 <= low_pct < high_pct <= 100");
        }
        String direction = textOrNull(c, "direction", "up", "down", "both");
        if ("up".equals(direction) && hi.asDouble() <= 0) {
            fail("pct_range direction='up' requires high_pct > 0");
        }
        if ("down".equals(direction) && lo.asDouble() >= 0) {
            fail("pct_range direction='down' requires low_pct < 0");
        }
        ObjectNode out = OM.createObjectNode().put("low_pct", lo.asDouble()).put("high_pct", hi.asDouble());
        if (direction != null) {
            out.put("direction", direction);
        }
        return new ParsedNode(IndicatorSpec.pctRange(lo.asDouble(), hi.asDouble(), direction), out);
    }

    static ParsedNode amplitudeIndicator(JsonNode c) {
        ParsedNode fields = amplitudeFields(c);
        ObjectNode out = OM.createObjectNode().put("indicator", "AMPLITUDE");
        out.setAll(fields.canonical());
        return new ParsedNode(fields.spec(), out);
    }

    static ParsedNode amplitudeFields(JsonNode c) {
        if (c.has("threshold")) {
            fail("AMPLITUDE uses canonical field 'value', not 'threshold'");
        }
        if (!">".equals(c.path("op").asText(""))) {
            fail("AMPLITUDE only supports op '>'");
        }
        double v = positiveDouble(c, "value", MAX_PCT);
        ObjectNode out = OM.createObjectNode().put("op", ">").put("value", v);
        return new ParsedNode(IndicatorSpec.amplitude(">", v), out);
    }

    static ParsedNode limitUpIndicator(JsonNode c, BoardLimitPolicy policy) {
        ParsedNode fields = limitUpFields(c, policy);
        ObjectNode out = OM.createObjectNode().put("indicator", "LIMIT_UP");
        out.setAll(fields.canonical());
        return new ParsedNode(fields.spec(), out);
    }

    static ParsedNode limitUpFields(JsonNode c, BoardLimitPolicy policy) {
        Double threshold = null;
        if (c.get("threshold") != null) {
            threshold = positiveDouble(c, "threshold", MAX_PCT);
        }
        if (c.get("value") != null) {
            double vv = positiveDouble(c, "value", MAX_PCT);
            if (threshold != null && Double.compare(threshold, vv) != 0) {
                fail("threshold and value must match for LIMIT_UP");
            }
            threshold = vv;
        }
        ObjectNode out = OM.createObjectNode();
        if (threshold != null) {
            out.put("threshold", threshold);
        }
        boolean stVal = false;
        JsonNode st = c.get("st");
        if (st != null) {
            if (!st.isBoolean()) {
                fail("st must be boolean");
            }
            stVal = st.asBoolean();
            out.put("st", stVal);
        }
        return new ParsedNode(IndicatorSpec.limitUp(threshold, stVal, policy), out);
    }
}
