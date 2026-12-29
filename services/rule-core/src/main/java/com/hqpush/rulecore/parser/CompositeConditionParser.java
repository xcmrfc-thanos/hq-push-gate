package com.hqpush.rulecore.parser;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.node.ArrayNode;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.hqpush.rulecore.parser.ScalarConditionParsers.ParsedNode;
import com.hqpush.rulecore.policy.BoardLimitPolicy;
import com.hqpush.rulecore.spec.CompositeSpec;
import com.hqpush.rulecore.spec.ConditionSpec;
import com.hqpush.rulecore.spec.IndicatorSpec;

import java.util.ArrayList;
import java.util.List;

import static com.hqpush.rulecore.parser.ConditionParser.OM;
import static com.hqpush.rulecore.parser.ConditionParser.fail;

/** 组合条件树（{@code all}/{@code any}，最大深度 2，单组 1~10 项）解析辅助器。 */
final class CompositeConditionParser {

    private static final int MAX_GROUP_DEPTH = 2;
    private static final int MAX_GROUP_ITEMS = 10;

    private CompositeConditionParser() {}

    static ParsedNode parseCompositeIndicator(JsonNode c, BoardLimitPolicy policy) {
        ParsedNode group = parseGroup(c, 1, policy);
        ObjectNode out = OM.createObjectNode().put("indicator", "COMPOSITE");
        out.setAll(group.canonical());
        return new ParsedNode(group.spec(), out);
    }

    private static ParsedNode parseGroup(JsonNode node, int depth, BoardLimitPolicy policy) {
        if (depth > MAX_GROUP_DEPTH) {
            fail("composite depth exceeds " + MAX_GROUP_DEPTH);
        }
        boolean hasAll = node.has("all");
        boolean hasAny = node.has("any");
        if (hasAll == hasAny) {
            fail("composite group must have exactly one of 'all' or 'any'");
        }
        String key = hasAll ? "all" : "any";
        JsonNode items = node.get(key);
        if (items == null || !items.isArray() || items.isEmpty() || items.size() > MAX_GROUP_ITEMS) {
            fail("composite group must have 1.." + MAX_GROUP_ITEMS + " items");
        }
        ArrayNode arr = OM.createArrayNode();
        List<ConditionSpec> specs = new ArrayList<>(items.size());
        for (JsonNode child : items) {
            if (child == null || !child.isObject()) {
                fail("composite item must be a JSON object");
            }
            ParsedNode parsed;
            if (child.has("all") || child.has("any")) {
                if (child.has("type")) {
                    fail("composite subgroup must not carry 'type'");
                }
                parsed = parseGroup(child, depth + 1, policy);
            } else {
                parsed = parseLeaf(child, policy);
            }
            arr.add(parsed.canonical());
            specs.add(parsed.spec());
        }
        ObjectNode out = OM.createObjectNode();
        out.set(key, arr);
        ConditionSpec spec = hasAll ? CompositeSpec.all(specs) : CompositeSpec.any(specs);
        return new ParsedNode(spec, out);
    }

    private static ParsedNode parseLeaf(JsonNode leaf, BoardLimitPolicy policy) {
        String type = leaf.path("type").asText("");
        ParsedNode inner = switch (type) {
            case "PRICE_ABOVE" -> ScalarConditionParsers.priceAbove(leaf);
            case "PRICE_BELOW" -> ScalarConditionParsers.priceBelow(leaf);
            case "PRICE_RANGE" -> ScalarConditionParsers.priceRange(leaf);
            case "PCT_CHANGE" -> ScalarConditionParsers.pctChange(leaf, policy);
            case "VOLUME_ABOVE" -> volumeLeaf(leaf, ">");
            case "VOLUME_BELOW" -> volumeLeaf(leaf, "<");
            case "AMOUNT_ABOVE" -> amountLeaf(leaf);
            case "PCT_RANGE" -> IndicatorConditionParsers.pctRangeFields(leaf);
            case "AMPLITUDE" -> IndicatorConditionParsers.amplitudeFields(leaf);
            case "LIMIT_UP" -> IndicatorConditionParsers.limitUpFields(leaf, policy);
            default -> fail("unsupported composite leaf type: " + type);
        };
        ObjectNode out = OM.createObjectNode().put("type", type);
        out.setAll(inner.canonical());
        return new ParsedNode(inner.spec(), out);
    }

    private static ParsedNode volumeLeaf(JsonNode leaf, String op) {
        double v = ScalarConditionParsers.positiveDouble(
                leaf, "threshold", ScalarConditionParsers.MAX_VOLUME);
        return new ParsedNode(IndicatorSpec.volume(op, v), OM.createObjectNode().put("threshold", v));
    }

    private static ParsedNode amountLeaf(JsonNode leaf) {
        double v = ScalarConditionParsers.positiveDouble(
                leaf, "threshold", ScalarConditionParsers.MAX_AMOUNT);
        return new ParsedNode(IndicatorSpec.amount(v), OM.createObjectNode().put("threshold", v));
    }
}
