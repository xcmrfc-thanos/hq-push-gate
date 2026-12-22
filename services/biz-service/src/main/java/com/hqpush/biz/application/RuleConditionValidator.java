// 规则条件 JSON 校验器（ADR-042 schema v2 + docs/14 P1-2 全量/组合条件规则扩展）。
// 规则侧 type 由 RuleMsg.ruleType 承载，顶层 condition JSON 不含 type；
// 组合条件通过 ruleType=INDICATOR + {"indicator":"COMPOSITE","all"|"any":[...]} 表达（不改冻结 Protobuf 枚举），
// 嵌套最大深度 2、单组 1~10 项，叶子节点携带 canonical type。
// 单一事实源 = tests/fixtures/conditions.v2.json（JUnit 与 pytest 消费同一文件）。
// 职责：validate + normalize（PCT_CHANGE 负幅值归一为 direction=down，与 Flink matchPctChange
// 幅值+方向语义对齐），返回 canonical JSON 供入库与 outbox 下发。
package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ArrayNode;
import com.fasterxml.jackson.databind.node.ObjectNode;

public final class RuleConditionValidator {

    private static final ObjectMapper OM = new ObjectMapper();
    private static final double MAX_PRICE = 1_000_000.0;
    private static final double MAX_PCT = 100.0;
    private static final double MAX_VOLUME = 1e12;
    private static final double MAX_AMOUNT = 1e15;
    private static final int MAX_GROUP_DEPTH = 2;
    private static final int MAX_GROUP_ITEMS = 10;

    private RuleConditionValidator() {}

    /** 校验并规范化；非法抛 IllegalArgumentException（RuleService 转 400）。返回 canonical JSON。 */
    public static String canonicalize(String ruleType, String conditionJson) {
        if (ruleType == null || ruleType.isBlank()) {
            fail("ruleType required");
        }
        JsonNode c = parse(conditionJson);
        if (!c.isObject()) {
            fail("condition must be a JSON object");
        }
        if (c.has("type")) {
            fail("condition must not carry 'type' (RuleMsg.ruleType is authoritative)");
        }
        boolean isComposite = "INDICATOR".equals(ruleType)
                && "COMPOSITE".equals(c.path("indicator").asText(""));
        if (!isComposite && (c.has("all") || c.has("any"))) {
            fail("groups ('all'/'any') are only allowed under INDICATOR/COMPOSITE");
        }
        ObjectNode out = switch (ruleType) {
            case "PRICE_ABOVE", "PRICE_BELOW" -> positive(c, "threshold", MAX_PRICE);
            case "PRICE_RANGE" -> range(c);
            case "PCT_CHANGE" -> pct(c);
            case "INDICATOR" -> indicator(c);
            default -> fail("unknown ruleType: " + ruleType);
        };
        overlay(c, out);
        return out.toString();
    }

    private static JsonNode parse(String conditionJson) {
        try {
            JsonNode n = OM.readTree(conditionJson == null ? "" : conditionJson);
            if (n == null || n.isMissingNode()) {
                fail("condition required");
            }
            return n;
        } catch (IllegalArgumentException e) {
            throw e;
        } catch (Exception e) {
            fail("condition is not valid JSON");
            return null; // unreachable
        }
    }

    private static ObjectNode positive(JsonNode c, String field, double max) {
        JsonNode v = c.get(field);
        if (v == null || !v.isNumber() || Double.isNaN(v.asDouble())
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
        JsonNode t = c.get("threshold");
        if (t == null) {
            if (!limitOn) {
                fail("threshold must be non-zero with |threshold| <= " + (long) MAX_PCT);
            }
        } else if (!t.isNumber() || Double.isNaN(t.asDouble())
                || t.asDouble() == 0 || Math.abs(t.asDouble()) > MAX_PCT) {
            fail("threshold must be non-zero with |threshold| <= " + (long) MAX_PCT);
        }
        double v = t == null ? 0 : t.asDouble();
        String direction = textOrNull(c, "direction", "up", "down", "both");
        // 负值 ≡ 跌幅别名：归一化为正幅值 + direction=down（与 Flink 幅值+方向语义对齐）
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
        if (v == null || !v.isNumber() || Double.isNaN(v.asDouble())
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
        if (v == null || !v.isNumber() || Double.isNaN(v.asDouble())
                || v.asDouble() <= 0 || v.asDouble() > MAX_AMOUNT) {
            fail("value must be a number in (0, " + MAX_AMOUNT + "]");
        }
        ObjectNode out = OM.createObjectNode();
        out.put("indicator", "AMOUNT");
        out.put("op", ">");
        out.put("value", v.asDouble());
        return out;
    }

    /** 振幅条件：op 仅支持 '>'，0 < value <= 100（单位 %）。 */
    private static ObjectNode amplitudeIndicator(JsonNode c) {
        String op = c.path("op").asText("");
        if (!">".equals(op)) {
            fail("AMPLITUDE only supports op '>'");
        }
        JsonNode v = c.get("value");
        if (v == null || !v.isNumber() || Double.isNaN(v.asDouble())
                || v.asDouble() <= 0 || v.asDouble() > MAX_PCT) {
            fail("value must be a number in (0, " + MAX_PCT + "]");
        }
        ObjectNode out = OM.createObjectNode();
        out.put("indicator", "AMPLITUDE");
        out.put("op", ">");
        out.put("value", v.asDouble());
        return out;
    }

    /**
     * 涨停条件：可选 threshold（value 为等价别名；默认 9.8，板块差异由实时引擎/默认值处理），
     * st 标记透传给实时/试算引擎以区分 ST 5% 阈值。
     */
    private static ObjectNode limitUpIndicator(JsonNode c) {
        JsonNode t = c.get("threshold");
        JsonNode v = c.get("value");
        ObjectNode out = OM.createObjectNode();
        out.put("indicator", "LIMIT_UP");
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
        if (!t.isNumber() || Double.isNaN(t.asDouble())
                || t.asDouble() <= 0 || t.asDouble() > MAX_PCT) {
            fail("threshold must be a number in (0, " + MAX_PCT + "]");
        }
        return t.asDouble();
    }

    private static ObjectNode pctRangeIndicator(JsonNode c) {
        ObjectNode out = pctRangeFields(c);
        out.put("indicator", "PCT_RANGE");
        return out;
    }

    private static ObjectNode pctRangeFields(JsonNode c) {
        JsonNode lo = c.get("low_pct");
        JsonNode hi = c.get("high_pct");
        if (lo == null || hi == null || !lo.isNumber() || !hi.isNumber()
                || Double.isNaN(lo.asDouble()) || Double.isNaN(hi.asDouble())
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
        ObjectNode group = compositeGroup(c, 1);
        ObjectNode out = OM.createObjectNode();
        out.put("indicator", "COMPOSITE");
        group.fields().forEachRemaining(e -> out.set(e.getKey(), e.getValue()));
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
            default -> fail("unsupported composite leaf type: " + type);
        };
        ObjectNode out = OM.createObjectNode();
        out.put("type", type);
        normalized.fields().forEachRemaining(e -> out.set(e.getKey(), e.getValue()));
        return out;
    }

    /** 公共叠加字段（docs/10 §11.0）：once/session/expire_at，可选；Flink 实时路径当前未强制。 */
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
        return null; // unreachable
    }

    private static <T> T fail(String msg) {
        throw new IllegalArgumentException(msg);
    }
}
