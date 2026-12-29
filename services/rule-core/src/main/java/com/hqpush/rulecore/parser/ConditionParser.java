package com.hqpush.rulecore.parser;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.hqpush.rulecore.policy.BoardLimitPolicy;
import com.hqpush.rulecore.spec.LifecyclePolicy;

import java.util.Objects;

/**
 * 规则条件解析与校验工厂（Factory 模式，参见 {@code docs/architecture/03-data-and-contracts.md}
 * 与 {@code docs/architecture/07-adr.md}）。
 *
 * <p>单次遍历同时完成 Schema 校验、字段归一化与不可变 {@link com.hqpush.rulecore.spec.ConditionSpec}
 * AST 编译，避免校验与求值逻辑分叉。</p>
 */
public final class ConditionParser {

    static final ObjectMapper OM = new ObjectMapper();

    private ConditionParser() {}

    /** 校验并编译 JSON 字符串条件，返回不可变 AST、生命周期与规范 JSON。 */
    public static ParsedCondition parse(String ruleType, String rawJson) {
        return parse(ruleType, rawJson, BoardLimitPolicy.DEFAULT);
    }

    /** 校验并编译 JSON 字符串条件，注入自定义板块涨跌停策略。 */
    public static ParsedCondition parse(String ruleType, String rawJson, BoardLimitPolicy policy) {
        if (ruleType == null || ruleType.isBlank()) {
            fail("ruleType required");
        }
        return parse(ruleType, readTree(rawJson), policy);
    }

    /** 校验并编译已解析的 {@link JsonNode} 条件。 */
    public static ParsedCondition parse(String ruleType, JsonNode rawCondition) {
        return parse(ruleType, rawCondition, BoardLimitPolicy.DEFAULT);
    }

    /** 校验并编译已解析的 {@link JsonNode} 条件，注入自定义板块涨跌停策略。 */
    public static ParsedCondition parse(
            String ruleType, JsonNode rawCondition, BoardLimitPolicy policy) {
        Objects.requireNonNull(policy, "policy");
        if (ruleType == null || ruleType.isBlank()) {
            fail("ruleType required");
        }
        if (rawCondition == null || !rawCondition.isObject()) {
            fail("condition must be a JSON object");
        }
        if (rawCondition.has("type")) {
            fail("condition must not carry 'type' (RuleMsg.ruleType is authoritative)");
        }
        boolean isComposite = "INDICATOR".equals(ruleType)
                && "COMPOSITE".equals(rawCondition.path("indicator").asText(""));
        if (!isComposite && (rawCondition.has("all") || rawCondition.has("any"))) {
            fail("groups ('all'/'any') are only allowed under INDICATOR/COMPOSITE");
        }
        ScalarConditionParsers.ParsedNode body = switch (ruleType) {
            case "PRICE_ABOVE" -> ScalarConditionParsers.priceAbove(rawCondition);
            case "PRICE_BELOW" -> ScalarConditionParsers.priceBelow(rawCondition);
            case "PRICE_RANGE" -> ScalarConditionParsers.priceRange(rawCondition);
            case "PCT_CHANGE" -> ScalarConditionParsers.pctChange(rawCondition, policy);
            case "INDICATOR" -> parseIndicator(rawCondition, policy);
            default -> fail("unknown ruleType: " + ruleType);
        };
        LifecyclePolicy lifecycle = parseOverlay(rawCondition, body.canonical());
        return new ParsedCondition(body.spec(), lifecycle, body.canonical());
    }

    /** 校验并返回规范化 {@link ObjectNode}（非法输入抛出 {@link IllegalArgumentException}）。 */
    public static ObjectNode validate(String ruleType, String rawJson) {
        return parse(ruleType, rawJson).canonical();
    }

    /** 校验并返回规范化 {@link ObjectNode}。 */
    public static ObjectNode validate(String ruleType, JsonNode rawCondition) {
        return parse(ruleType, rawCondition).canonical();
    }

    /** 校验并返回规范化 JSON 字符串。 */
    public static String canonicalize(String ruleType, String rawJson) {
        return parse(ruleType, rawJson).canonicalJson();
    }

    private static ScalarConditionParsers.ParsedNode parseIndicator(
            JsonNode c, BoardLimitPolicy policy) {
        String ind = c.path("indicator").asText("");
        return switch (ind) {
            case "VOLUME" -> IndicatorConditionParsers.volumeIndicator(c);
            case "AMOUNT" -> IndicatorConditionParsers.amountIndicator(c);
            case "PCT_RANGE" -> IndicatorConditionParsers.pctRangeIndicator(c);
            case "AMPLITUDE" -> IndicatorConditionParsers.amplitudeIndicator(c);
            case "LIMIT_UP" -> IndicatorConditionParsers.limitUpIndicator(c, policy);
            case "COMPOSITE" -> CompositeConditionParser.parseCompositeIndicator(c, policy);
            default -> fail("unsupported realtime indicator: " + ind);
        };
    }

    private static LifecyclePolicy parseOverlay(JsonNode c, ObjectNode out) {
        boolean onceVal = false;
        JsonNode once = c.get("once");
        if (once != null) {
            if (!once.isBoolean()) {
                fail("once must be boolean");
            }
            if (once.asBoolean()) {
                onceVal = true;
                out.put("once", true);
            }
        }
        String session = textOrNull(c, "session", "open", "close", "all");
        if (session != null) {
            out.put("session", session);
        }
        long expireAt = 0L;
        JsonNode exp = c.get("expire_at");
        if (exp != null) {
            if (!exp.isIntegralNumber() || exp.asLong() < 1) {
                fail("expire_at must be epoch millis >= 1");
            }
            expireAt = exp.asLong();
            out.put("expire_at", expireAt);
        }
        return new LifecyclePolicy(onceVal, session == null ? "all" : session, expireAt);
    }

    private static JsonNode readTree(String rawJson) {
        try {
            JsonNode node = OM.readTree(rawJson == null ? "" : rawJson);
            if (node == null || node.isMissingNode()) {
                fail("condition required");
            }
            return node;
        } catch (IllegalArgumentException e) {
            throw e;
        } catch (Exception e) {
            fail("condition is not valid JSON");
            return null;
        }
    }

    static String textOrNull(JsonNode c, String field, String... allowed) {
        JsonNode v = c.get(field);
        if (v == null) {
            return null;
        }
        String s = v.asText();
        for (String a : allowed) {
            if (a.equals(s)) {
                return s;
            }
        }
        fail(field + " must be one of: " + String.join("/", allowed));
        return null;
    }

    static <T> T fail(String msg) {
        throw new IllegalArgumentException(msg);
    }
}
