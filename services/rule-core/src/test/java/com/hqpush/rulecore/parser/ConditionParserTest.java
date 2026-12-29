package com.hqpush.rulecore.parser;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.hqpush.rulecore.spec.CompositeSpec;
import com.hqpush.rulecore.spec.PctChangeSpec;
import com.hqpush.rulecore.spec.QuoteSnapshot;
import org.junit.jupiter.api.Test;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Iterator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * {@link ConditionParser} 单元测试：消费公共条件 fixture 并验证 ST 透传、AMPLITUDE/LIMIT_UP 与组合树编译。
 */
class ConditionParserTest {

    private static final ObjectMapper OM = new ObjectMapper();

    private static Path fixtureDir() {
        Path fromModule = Path.of("..", "..", "proto", "fixtures", "conditions");
        return Files.isDirectory(fromModule) ? fromModule : Path.of("proto", "fixtures", "conditions");
    }

    private static JsonNode loadCases(String name) throws Exception {
        return OM.readTree(Files.readAllBytes(fixtureDir().resolve(name + ".json"))).path("cases");
    }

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
    void validRuleFixtureCasesCompileAndCanonicalize() throws Exception {
        JsonNode cases = loadCases("valid_rule");
        assertTrue(cases.isArray() && !cases.isEmpty());
        for (JsonNode c : cases) {
            String rt = c.path("ruleType").asText();
            ParsedCondition parsed = ConditionParser.parse(rt, c.path("input"));
            assertTrue(jsonEquals(parsed.canonical(), c.path("canonical")),
                    "node canonical mismatch: " + c.path("name").asText() + " -> " + parsed.canonical());
            ObjectNode fromStr = ConditionParser.validate(rt, OM.writeValueAsString(c.path("input")));
            assertTrue(jsonEquals(fromStr, c.path("canonical")),
                    "string canonical mismatch: " + c.path("name").asText() + " -> " + fromStr);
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
                    () -> ConditionParser.parse(rt, c.path("input")),
                    "must reject node: " + c.path("name").asText());
            assertThrows(IllegalArgumentException.class,
                    () -> ConditionParser.validate(rt, raw),
                    "must reject string: " + c.path("name").asText());
        }
    }

    @Test
    void pctChangeLimitPreservesStBooleanAndCompilesSpec() {
        ParsedCondition stTrue = ConditionParser.parse("PCT_CHANGE",
                "{\"limit\":true,\"direction\":\"up\",\"st\":true}");
        assertTrue(stTrue.canonical().path("st").asBoolean());
        assertFalse(stTrue.canonical().has("threshold"));
        PctChangeSpec spec = assertInstanceOf(PctChangeSpec.class, stTrue.spec());
        assertTrue(spec.limit() && spec.st());
        assertTrue(spec.matches(new QuoteSnapshot(10.49, 10.0, 0, 0, 0, 0, 1L, false), "A_SHARE", "600000"));

        ObjectNode stFalse = ConditionParser.validate("PCT_CHANGE",
                "{\"limit\":true,\"direction\":\"down\",\"threshold\":9.8,\"st\":false}");
        assertTrue(stFalse.has("st") && !stFalse.path("st").asBoolean());

        assertThrows(IllegalArgumentException.class, () ->
                ConditionParser.validate("PCT_CHANGE", "{\"limit\":true,\"direction\":\"up\",\"st\":\"true\"}"));
        assertThrows(IllegalArgumentException.class, () ->
                ConditionParser.validate("PCT_CHANGE", "{\"limit\":true,\"direction\":\"both\",\"threshold\":9.8}"));
    }

    @Test
    void amplitudeRejectsThresholdAliasStandaloneAndInComposite() {
        ObjectNode ok = ConditionParser.validate("INDICATOR",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":6.5}");
        assertEquals(6.5, ok.path("value").asDouble());

        for (String bad : new String[]{
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"threshold\":6.5}",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":6.5,\"threshold\":6.5}",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\"<\",\"value\":6.5}",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":0}",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":100.1}",
                "{\"indicator\":\"COMPOSITE\",\"all\":[{\"type\":\"AMPLITUDE\",\"op\":\">\",\"threshold\":5}]}"
        }) {
            assertThrows(IllegalArgumentException.class,
                    () -> ConditionParser.validate("INDICATOR", bad), bad);
        }
    }

    @Test
    void compositeCompilesAmplitudeLimitUpAndOverlayLifecycle() {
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
        ParsedCondition parsed = ConditionParser.parse("INDICATOR", raw);
        assertInstanceOf(CompositeSpec.class, parsed.spec());
        assertTrue(parsed.lifecycle().once());
        assertEquals("open", parsed.lifecycle().session());
        assertEquals(1790000000000L, parsed.lifecycle().expireAtMs());

        QuoteSnapshot hit = new QuoteSnapshot(10.49, 10.0, 10.5, 9.9, 100, 1e6, 1L, true);
        assertTrue(parsed.spec().matches(hit, "A_SHARE", "600000"));
        assertEquals(19.8, parsed.canonical().path("all").get(1).path("any").get(1).path("threshold").asDouble());
    }

    @Test
    void compositeLimitsWindowSecAndPctRangeValidation() {
        StringBuilder over10 = new StringBuilder("{\"indicator\":\"COMPOSITE\",\"all\":[");
        for (int i = 0; i < 11; i++) {
            if (i > 0) {
                over10.append(',');
            }
            over10.append("{\"type\":\"PRICE_ABOVE\",\"threshold\":10}");
        }
        over10.append("]}");
        assertThrows(IllegalArgumentException.class, () -> ConditionParser.validate("INDICATOR", over10.toString()));

        ParsedCondition spike = ConditionParser.parse("PCT_CHANGE",
                "{\"threshold\":3,\"direction\":\"up\",\"window_sec\":60}");
        PctChangeSpec pcs = assertInstanceOf(PctChangeSpec.class, spike.spec());
        assertTrue(pcs.isSpike());
        assertTrue(pcs.toSpikeSpec().matches(10.0, 10.35));

        assertThrows(IllegalArgumentException.class, () ->
                ConditionParser.validate("PCT_CHANGE", "{\"threshold\":3,\"window_sec\":4}"));
        assertThrows(IllegalArgumentException.class, () ->
                ConditionParser.validate("INDICATOR",
                        "{\"indicator\":\"PCT_RANGE\",\"low_pct\":-5,\"high_pct\":0,\"direction\":\"up\"}"));
    }
}
