package com.hqpush.rulecore;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ArrayNode;
import com.fasterxml.jackson.databind.node.ObjectNode;

/**
 * 规则条件 JSON 校验与规范化器（全栈唯一事实源）。
 *
 * <p>规则类型由 {@code ruleType} 承载，顶层条件 JSON 禁止携带 {@code type}；
 * 组合条件通过 {@code ruleType=INDICATOR} 与 {@code {"indicator":"COMPOSITE","all"|"any":[...]}} 表达，
 * 嵌套最大深度 2，单组 1~10 项，叶子节点携带规范 {@code type}。
 * 规范化输出用于业务库持久化、outbox 下发以及实时/试算引擎求值。</p>
 */
public final class RuleConditionValidator {

    private static final ObjectMapper OM = new ObjectMapper();
    private static final double MAX_PRICE = 1_000_000.0;
    private static final double MAX_PCT = 100.0;
    private static final double MAX_VOLUME = 1e12;
    private static final double MAX_AMOUNT = 1e15;
    private static final int MAX_GROUP_DEPTH = 2;
    private static final int MAX_GROUP_ITEMS = 10;

    private RuleConditionValidator() {}

    /**
     * 校验并规范化 JSON 字符串形式的行情规则条件。
     *
     * @param ruleType 规则类型（PRICE_ABOVE / PRICE_BELOW / PRICE_RANGE / PCT_CHANGE / INDICATOR）
     * @param rawJson  原始条件 JSON 字符串
     * @return 规范化后的 {@link ObjectNode}
     * @throws IllegalArgumentException 输入非法时抛出
     */
    public static ObjectNode validate(String ruleType, String rawJson) {
        if (ruleType == null || ruleType.isBlank()) {
            fail("ruleType required");
        }
        return validate(ruleType, parse(rawJson));
    }

    /**
     * 校验并规范化已解析的 {@link JsonNode} 行情规则条件。
     *
     * @param ruleType     规则类型
     * @param rawCondition 原始条件节点
     * @return 规范化后的 {@link ObjectNode}
     * @throws IllegalArgumentException 输入非法时抛出
     */
    public static ObjectNode validate(String ruleType, JsonNode rawCondition) {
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
        ObjectNode out = switch (ruleType) {
            case "PRICE_ABOVE", "PRICE_BELOW" -> positive(rawCondition, "threshold", MAX_PRICE);
            case "PRICE_RANGE" -> range(rawCondition);
            case "PCT_CHANGE" -> pct(rawCondition);
            case "INDICATOR" -> indicator(rawCondition);
            default -> fail("unknown ruleType: " + ruleType);
        };
        overlay(rawCondition, out);
        return out;
    }

    /**
     * 校验并返回规范化 JSON 字符串，等价于 {@code validate(ruleType, rawJson).toString()}。
     *
     * @param ruleType 规则类型
     * @param rawJson  原始条件 JSON 字符串
     * @return 规范化 JSON 文本
     * @throws IllegalArgumentException 输入非法时抛出
     */
    public static String canonicalize(String ruleType, String rawJson) {
        return validate(ruleType, rawJson).toString();
    }

    private static JsonNode parse(String rawJson) {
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

    private static ObjectNode positive(JsonNode c, String field, double max) {
        JsonNode v = c.get(field);
        if (v == null || !v.isNumber() || !Double.isFinite(v.asDouble())
                || v.asDouble() <= 0 || v.asDouble() > max) {
            fail(field + " must be a number in (0, " + max + "]");
        }
        ObjectNode out = OM.createObjectNode();
        out.put(field, v.asDouble());
        return out;
    }

    private static ObjectNode range(JsonNode c) {
        JsonNode lo = c.get("low");
        JsonNode hi = c.get("high");
        if (lo == null || hi == null || !lo.isNumber() || !hi.isNumber()
                || !Double.isFinite(lo.asDouble()) || !Double.isFinite(hi.asDouble())
                || lo.asDouble() <= 0 || hi.asDouble() > MAX_PRICE || lo.asDouble() >= hi.asDouble()) {
            fail("range must satisfy 0 < low < high <= " + MAX_PRICE);
        }
        ObjectNode out = OM.createObjectNode();
        out.put("low", lo.asDouble());
        out.put("high", hi.asDouble());
        return out;
    }

    private static ObjectNode pct(JsonNode c) {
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
        double v = t == null ? 0 : t.asDouble();
        String direction = textOrNull(c, "direction", "up", "down", "both");
        if (t != null && v < 0) {
            if ("up".equals(direction)) {
                fail("negative threshold conflicts with direction='up'");
            }
            direction = "down";
            v = -v;
        }
        if (limitOn && !"up".equals(direction) && !"down".equals(direction)) {
            fail("limit=true requires explicit direction 'up' or 'down'");
        }
        Integer windowSec = null;
        JsonNode ws = c.get("window_sec");
        if (ws != null) {
            if (!ws.isIntegralNumber() || ws.asInt() < 5 || ws.asInt() > 3600) {
                fail("window_sec must be an integer in 5..3600");
            }
            windowSec = ws.asInt();
        }
        ObjectNode out = OM.createObjectNode();
        if (t != null) {
            out.put("threshold", v);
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
        return out;
    }

    private static ObjectNode indicator(JsonNode c) {
        String ind = c.path("indicator").asText("");
        return switch (ind) {
            case "VOLUME" -> volumeIndicator(c);
            case "AMOUNT" -> amountIndicator(c);
            case "PCT_RANGE" -> pctRangeIndicator(c);
            case "AMPLITUDE" -> amplitudeIndicator(c);
            case "LIMIT_UP" -> limitUpIndicator(c);
            case "COMPOSITE" -> compositeIndicator(c);
            default -> fail("unsupported realtime indicator: " + ind);
        };
    }

    private static ObjectNode volumeIndicator(JsonNode c) {
        String op = c.path("op").asText("");
        if (!">".equals(op) && !"<".equals(op)) {
            fail("VOLUME only supports op '>' or '<'");
        }
        JsonNode v = c.get("value");
        if (v == null || !v.isNumber() || !Double.isFinite(v.asDouble())
                || v.asDouble() <= 0 || v.asDouble() > MAX_VOLUME) {
            fail("value must be a number in (0, " + MAX_VOLUME + "]");
        }
        ObjectNode out = OM.createObjectNode();
        out.put("indicator", "VOLUME");
        out.put("op", op);
        out.put("value", v.asDouble());
        return out;
    }

    private static ObjectNode amountIndicator(JsonNode c) {
        if (!">".equals(c.path("op").asText(""))) {
            fail("AMOUNT only supports op '>'");
        }
        JsonNode v = c.get("value");
        if (v == null || !v.isNumber() || !Double.isFinite(v.asDouble())
                || v.asDouble() <= 0 || v.asDouble() > MAX_AMOUNT) {
            fail("value must be a number in (0, " + MAX_AMOUNT + "]");
        }
        ObjectNode out = OM.createObjectNode();
        out.put("indicator", "AMOUNT");
        out.put("op", ">");
        out.put("value", v.asDouble());
        return out;
    }

    private static ObjectNode amplitudeIndicator(JsonNode c) {
        ObjectNode out = OM.createObjectNode();
        out.put("indicator", "AMPLITUDE");
        out.setAll(amplitudeFields(c));
        return out;
    }

    /** 振幅条件规范字段：仅允许 op='>' 且规范字段为 value（0 < value <= 100），拒绝 threshold 别名。 */
    private static ObjectNode amplitudeFields(JsonNode c) {
        if (c.has("threshold")) {
            fail("AMPLITUDE uses canonical field 'value', not 'threshold'");
        }
        if (!">".equals(c.path("op").asText(""))) {
            fail("AMPLITUDE only supports op '>'");
        }
        JsonNode v = c.get("value");
        if (v == null || !v.isNumber() || !Double.isFinite(v.asDouble())
                || v.asDouble() <= 0 || v.asDouble() > MAX_PCT) {
            fail("value must be a number in (0, " + MAX_PCT + "]");
        }
        ObjectNode out = OM.createObjectNode();
        out.put("op", ">");
        out.put("value", v.asDouble());
        return out;
    }

    private static ObjectNode limitUpIndicator(JsonNode c) {
        ObjectNode out = OM.createObjectNode();
        out.put("indicator", "LIMIT_UP");
        out.setAll(limitUpFields(c));
        return out;
    }

    /** 涨停条件规范字段：可选 threshold（兼容 value 别名，默认按板块 9.8% 计算），可选布尔 st。 */
    private static ObjectNode limitUpFields(JsonNode c) {
        JsonNode t = c.get("threshold");
        JsonNode v = c.get("value");
        Double threshold = null;
        if (t != null) {
            threshold = limitUpThreshold(t);
        }
        if (v != null) {
            double vv = limitUpThreshold(v);
            if (threshold != null && Double.compare(threshold, vv) != 0) {
                fail("threshold and value must match for LIMIT_UP");
            }
            threshold = vv;
        }
        ObjectNode out = OM.createObjectNode();
        if (threshold != null) {
            out.put("threshold", threshold);
        }
        JsonNode st = c.get("st");
        if (st != null) {
            if (!st.isBoolean()) {
                fail("st must be boolean");
            }
            out.put("st", st.asBoolean());
        }
        return out;
    }

    private static double limitUpThreshold(JsonNode t) {
        if (!t.isNumber() || !Double.isFinite(t.asDouble())
                || t.asDouble() <= 0 || t.asDouble() > MAX_PCT) {
            fail("threshold must be a number in (0, " + MAX_PCT + "]");
        }
        return t.asDouble();
    }

    private static ObjectNode pctRangeIndicator(JsonNode c) {
        ObjectNode out = OM.createObjectNode();
        out.put("indicator", "PCT_RANGE");
        out.setAll(pctRangeFields(c));
        return out;
    }

    private static ObjectNode pctRangeFields(JsonNode c) {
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
        ObjectNode out = OM.createObjectNode();
        out.put("low_pct", lo.asDouble());
        out.put("high_pct", hi.asDouble());
        if (direction != null) {
            out.put("direction", direction);
        }
        return out;
    }

    private static ObjectNode compositeIndicator(JsonNode c) {
        ObjectNode out = OM.createObjectNode();
        out.put("indicator", "COMPOSITE");
        out.setAll(compositeGroup(c, 1));
        return out;
    }

    private static ObjectNode compositeGroup(JsonNode node, int depth) {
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
        for (JsonNode child : items) {
            if (child == null || !child.isObject()) {
                fail("composite item must be a JSON object");
            }
            if (child.has("all") || child.has("any")) {
                if (child.has("type")) {
                    fail("composite subgroup must not carry 'type'");
                }
                arr.add(compositeGroup(child, depth + 1));
            } else {
                arr.add(compositeLeaf(child));
            }
        }
        ObjectNode out = OM.createObjectNode();
        out.set(key, arr);
        return out;
    }

    private static ObjectNode compositeLeaf(JsonNode leaf) {
        String type = leaf.path("type").asText("");
        ObjectNode normalized = switch (type) {
            case "PRICE_ABOVE", "PRICE_BELOW" -> positive(leaf, "threshold", MAX_PRICE);
            case "PRICE_RANGE" -> range(leaf);
            case "PCT_CHANGE" -> pct(leaf);
            case "VOLUME_ABOVE", "VOLUME_BELOW" -> positive(leaf, "threshold", MAX_VOLUME);
            case "AMOUNT_ABOVE" -> positive(leaf, "threshold", MAX_AMOUNT);
            case "PCT_RANGE" -> pctRangeFields(leaf);
            case "AMPLITUDE" -> amplitudeFields(leaf);
            case "LIMIT_UP" -> limitUpFields(leaf);
            default -> fail("unsupported composite leaf type: " + type);
        };
        ObjectNode out = OM.createObjectNode();
        out.put("type", type);
        out.setAll(normalized);
        return out;
    }

    /** 公共叠加生命周期字段：once / session / expire_at。 */
    private static void overlay(JsonNode c, ObjectNode out) {
        JsonNode once = c.get("once");
        if (once != null) {
            if (!once.isBoolean()) {
                fail("once must be boolean");
            }
            if (once.asBoolean()) {
                out.put("once", true);
            }
        }
        String session = textOrNull(c, "session", "open", "close", "all");
        if (session != null) {
            out.put("session", session);
        }
        JsonNode exp = c.get("expire_at");
        if (exp != null) {
            if (!exp.isIntegralNumber() || exp.asLong() < 1) {
                fail("expire_at must be epoch millis >= 1");
            }
            out.put("expire_at", exp.asLong());
        }
    }

    private static String textOrNull(JsonNode c, String field, String... allowed) {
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

    private static <T> T fail(String msg) {
        throw new IllegalArgumentException(msg);
    }
}
