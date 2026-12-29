package com.hqpush.rulecore;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import org.junit.jupiter.api.Test;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Iterator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * {@link RuleConditionValidator} 单元测试：覆盖公共 fixture 与新增规范校验语义。
 */
class RuleConditionValidatorTest {

    private static final ObjectMapper OM = new ObjectMapper();

    private static Path fixtureDir() {
        Path fromModule = Path.of("..", "..", "proto", "fixtures", "conditions");
        if (Files.isDirectory(fromModule)) {
            return fromModule;
        }
        return Path.of("proto", "fixtures", "conditions");
    }

    private static JsonNode loadCases(String name) throws Exception {
        return OM.readTree(Files.readAllBytes(fixtureDir().resolve(name + ".json"))).path("cases");
    }

    /** 数值跨型相等（如 5 与 5.0 视为相等），其余 JSON 结构递归比较。 */
    private static boolean jsonEquals(JsonNode a, JsonNode b) {
        if (a.isNumber() && b.isNumber()) {
            return Double.compare(a.doubleValue(), b.doubleValue()) == 0;
        }
        if (a.isObject() && b.isObject()) {
            if (a.size() != b.size()) {
                return false;
            }
            Iterator<String> it = a.fieldNames();
            while (it.hasNext()) {
                String f = it.next();
                if (!b.has(f) || !jsonEquals(a.get(f), b.get(f))) {
                    return false;
                }
            }
            return true;
        }
        if (a.isArray() && b.isArray()) {
            if (a.size() != b.size()) {
                return false;
            }
            for (int i = 0; i < a.size(); i++) {
                if (!jsonEquals(a.get(i), b.get(i))) {
                    return false;
                }
            }
            return true;
        }
        return a.equals(b);
    }

    @Test
    void validRuleFixtureCasesProduceCanonical() throws Exception {
        JsonNode cases = loadCases("valid_rule");
        assertTrue(cases.isArray() && !cases.isEmpty());
        for (JsonNode c : cases) {
            String rt = c.path("ruleType").asText();
            ObjectNode outFromNode = RuleConditionValidator.validate(rt, c.path("input"));
            assertTrue(jsonEquals(outFromNode, c.path("canonical")),
                    "node canonical mismatch: " + c.path("name").asText() + " -> " + outFromNode);

            ObjectNode outFromStr = RuleConditionValidator.validate(rt, OM.writeValueAsString(c.path("input")));
            assertTrue(jsonEquals(outFromStr, c.path("canonical")),
                    "string canonical mismatch: " + c.path("name").asText() + " -> " + outFromStr);
        }
    }

    @Test
    void invalidRuleFixtureCasesRejected() throws Exception {
        JsonNode cases = loadCases("invalid_rule");
        assertTrue(cases.isArray() && !cases.isEmpty());
        for (JsonNode c : cases) {
            String rt = c.path("ruleType").asText();
            String raw = OM.writeValueAsString(c.path("input"));
            assertThrows(IllegalArgumentException.class,
                    () -> RuleConditionValidator.validate(rt, c.path("input")),
                    "must reject node: " + c.path("name").asText());
            assertThrows(IllegalArgumentException.class,
                    () -> RuleConditionValidator.validate(rt, raw),
                    "must reject string: " + c.path("name").asText());
        }
    }

    @Test
    void pctChangeLimitPreservesStBoolean() {
        ObjectNode stTrue = RuleConditionValidator.validate("PCT_CHANGE",
                "{\"limit\":true,\"direction\":\"up\",\"st\":true}");
        assertTrue(stTrue.path("limit").asBoolean());
        assertEquals("up", stTrue.path("direction").asText());
        assertTrue(stTrue.has("st"));
        assertTrue(stTrue.path("st").asBoolean());
        assertFalse(stTrue.has("threshold"));

        ObjectNode stFalse = RuleConditionValidator.validate("PCT_CHANGE",
                "{\"limit\":true,\"direction\":\"down\",\"threshold\":9.8,\"st\":false}");
        assertTrue(stFalse.path("limit").asBoolean());
        assertEquals("down", stFalse.path("direction").asText());
        assertEquals(9.8, stFalse.path("threshold").asDouble());
        assertTrue(stFalse.has("st"));
        assertFalse(stFalse.path("st").asBoolean());

        assertThrows(IllegalArgumentException.class, () ->
                RuleConditionValidator.validate("PCT_CHANGE",
                        "{\"limit\":true,\"direction\":\"up\",\"st\":\"true\"}"));
        assertThrows(IllegalArgumentException.class, () ->
                RuleConditionValidator.validate("PCT_CHANGE",
                        "{\"limit\":true,\"direction\":\"both\",\"threshold\":9.8}"));
    }

    @Test
    void amplitudeRejectsThresholdAliasStandaloneAndInComposite() {
        ObjectNode ok = RuleConditionValidator.validate("INDICATOR",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":6.5}");
        assertEquals("AMPLITUDE", ok.path("indicator").asText());
        assertEquals(">", ok.path("op").asText());
        assertEquals(6.5, ok.path("value").asDouble());

        for (String bad : new String[]{
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"threshold\":6.5}",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":6.5,\"threshold\":6.5}",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\"<\",\"value\":6.5}",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":0}",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":100.1}"
        }) {
            assertThrows(IllegalArgumentException.class,
                    () -> RuleConditionValidator.validate("INDICATOR", bad), bad);
        }

        String compBad = "{\"indicator\":\"COMPOSITE\",\"all\":["
                + "{\"type\":\"AMPLITUDE\",\"op\":\">\",\"threshold\":5.0}]}";
        assertThrows(IllegalArgumentException.class,
                () -> RuleConditionValidator.validate("INDICATOR", compBad));
    }

    @Test
    void compositeAllowsAmplitudeAndLimitUpLeaves() {
        String raw = """
                {
                  "indicator": "COMPOSITE",
                  "all": [
                    {"type": "AMPLITUDE", "op": ">", "value": 5.5},
                    {
                      "any": [
                        {"type": "LIMIT_UP", "st": true},
                        {"type": "LIMIT_UP", "value": 19.8, "st": false},
                        {"type": "PCT_CHANGE", "limit": true, "direction": "up", "st": true}
                      ]
                    }
                  ],
                  "once": true,
                  "session": "open",
                  "expire_at": 1790000000000
                }
                """;
        ObjectNode out = RuleConditionValidator.validate("INDICATOR", raw);
        assertEquals("COMPOSITE", out.path("indicator").asText());
        assertTrue(out.path("once").asBoolean());
        assertEquals("open", out.path("session").asText());
        assertEquals(1790000000000L, out.path("expire_at").asLong());

        JsonNode items = out.path("all");
        assertEquals(2, items.size());
        assertEquals("AMPLITUDE", items.get(0).path("type").asText());
        assertEquals(5.5, items.get(0).path("value").asDouble());

        JsonNode nested = items.get(1).path("any");
        assertEquals(3, nested.size());
        assertEquals("LIMIT_UP", nested.get(0).path("type").asText());
        assertTrue(nested.get(0).path("st").asBoolean());
        assertFalse(nested.get(0).has("threshold"));

        assertEquals("LIMIT_UP", nested.get(1).path("type").asText());
        assertEquals(19.8, nested.get(1).path("threshold").asDouble());
        assertFalse(nested.get(1).path("st").asBoolean());

        assertEquals("PCT_CHANGE", nested.get(2).path("type").asText());
        assertTrue(nested.get(2).path("limit").asBoolean());
        assertTrue(nested.get(2).path("st").asBoolean());
    }

    @Test
    void compositeEnforcesMaxItemsAndRejectsInvalidInputs() {
        StringBuilder sb = new StringBuilder("{\"indicator\":\"COMPOSITE\",\"all\":[");
        for (int i = 0; i < 11; i++) {
            if (i > 0) {
                sb.append(',');
            }
            sb.append("{\"type\":\"PRICE_ABOVE\",\"threshold\":10}");
        }
        sb.append("]}");
        assertThrows(IllegalArgumentException.class,
                () -> RuleConditionValidator.validate("INDICATOR", sb.toString()));

        assertThrows(IllegalArgumentException.class,
                () -> RuleConditionValidator.validate("", "{}"));
        assertThrows(IllegalArgumentException.class,
                () -> RuleConditionValidator.validate("PRICE_ABOVE", "not-json"));
        assertThrows(IllegalArgumentException.class,
                () -> RuleConditionValidator.validate("PRICE_ABOVE", "{\"type\":\"PRICE_ABOVE\",\"threshold\":10}"));
    }

    @Test
    void pctWindowSecAndPctRangeDirectionValidation() {
        ObjectNode win = RuleConditionValidator.validate("PCT_CHANGE",
                "{\"threshold\":3,\"direction\":\"up\",\"window_sec\":60}");
        assertEquals(60, win.path("window_sec").asInt());

        assertThrows(IllegalArgumentException.class, () ->
                RuleConditionValidator.validate("PCT_CHANGE", "{\"threshold\":3,\"window_sec\":4}"));
        assertThrows(IllegalArgumentException.class, () ->
                RuleConditionValidator.validate("PCT_CHANGE", "{\"threshold\":3,\"window_sec\":3601}"));
        assertThrows(IllegalArgumentException.class, () ->
                RuleConditionValidator.validate("INDICATOR",
                        "{\"indicator\":\"PCT_RANGE\",\"low_pct\":-5,\"high_pct\":0,\"direction\":\"up\"}"));
        assertThrows(IllegalArgumentException.class, () ->
                RuleConditionValidator.validate("INDICATOR",
                        "{\"indicator\":\"PCT_RANGE\",\"low_pct\":0,\"high_pct\":5,\"direction\":\"down\"}"));
    }
}
