// 规则条件校验器用例（ADR-042）：消费 tests/fixtures/conditions.v2.json（单一事实源，与 pytest 同源）。
// 路径口径：surefire 工作目录 = 模块根（services/biz-service），fixture 在仓库根 tests/ 下。
package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.junit.jupiter.api.Test;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Iterator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

class RuleConditionValidatorTest {

    private static final ObjectMapper OM = new ObjectMapper();

    private static JsonNode fixture() throws Exception {
        Path dir = Path.of("..", "..", "proto", "fixtures", "conditions");
        var root = OM.createObjectNode();
        for (String name : new String[]{"valid_rule", "invalid_rule"}) {
            root.set(name, OM.readTree(Files.readAllBytes(dir.resolve(name + ".json"))).path("cases"));
        }
        return root;
    }

    /** 数值跨型相等（IntNode 5 与 DoubleNode 5.0 视为相等），其余结构递归比较。 */
    private static boolean jsonEquals(JsonNode a, JsonNode b) {
        if (a.isNumber() && b.isNumber()) {
            return a.doubleValue() == b.doubleValue();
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
    void validRuleCasesProduceCanonical() throws Exception {
        for (JsonNode c : fixture().path("valid_rule")) {
            String out = RuleConditionValidator.canonicalize(
                    c.path("ruleType").asText(), OM.writeValueAsString(c.path("input")));
            assertTrue(jsonEquals(OM.readTree(out), c.path("canonical")),
                    "canonical mismatch: " + c.path("name").asText() + " -> " + out);
        }
    }

    @Test
    void invalidRuleCasesRejected() throws Exception {
        for (JsonNode c : fixture().path("invalid_rule")) {
            assertThrows(IllegalArgumentException.class,
                    () -> RuleConditionValidator.canonicalize(
                            c.path("ruleType").asText(), OM.writeValueAsString(c.path("input"))),
                    "must reject: " + c.path("name").asText());
        }
    }

    @Test
    void pctLimitAllowsOmittedThreshold() throws Exception {
        String out = RuleConditionValidator.canonicalize("PCT_CHANGE",
                "{\"limit\":true,\"direction\":\"up\"}");
        JsonNode n = OM.readTree(out);
        assertFalse(n.has("threshold"), "limit=true 时 threshold 可省略");
        assertTrue(n.path("limit").asBoolean());
        assertEquals("up", n.path("direction").asText());
    }

    @Test
    void pctWindowSecValidatedAndPreserved() throws Exception {
        JsonNode min = OM.readTree(RuleConditionValidator.canonicalize("PCT_CHANGE",
                "{\"threshold\":3,\"window_sec\":5}"));
        assertEquals(5, min.path("window_sec").asInt());
        JsonNode max = OM.readTree(RuleConditionValidator.canonicalize("PCT_CHANGE",
                "{\"threshold\":3,\"direction\":\"up\",\"window_sec\":3600}"));
        assertEquals(3600, max.path("window_sec").asInt());

        assertThrows(IllegalArgumentException.class, () ->
                RuleConditionValidator.canonicalize("PCT_CHANGE",
                        "{\"threshold\":3,\"window_sec\":4}"));
        assertThrows(IllegalArgumentException.class, () ->
                RuleConditionValidator.canonicalize("PCT_CHANGE",
                        "{\"threshold\":3,\"window_sec\":3601}"));
        assertThrows(IllegalArgumentException.class, () ->
                RuleConditionValidator.canonicalize("PCT_CHANGE",
                        "{\"threshold\":3,\"window_sec\":30.5}"));
    }

    @Test
    void pctRangeRejectsContradictoryDirection() throws Exception {
        assertThrows(IllegalArgumentException.class, () ->
                RuleConditionValidator.canonicalize("INDICATOR",
                        "{\"indicator\":\"PCT_RANGE\",\"low_pct\":-5,\"high_pct\":0,\"direction\":\"up\"}"));
        assertThrows(IllegalArgumentException.class, () ->
                RuleConditionValidator.canonicalize("INDICATOR",
                        "{\"indicator\":\"PCT_RANGE\",\"low_pct\":0,\"high_pct\":5,\"direction\":\"down\"}"));
        String up = RuleConditionValidator.canonicalize("INDICATOR",
                "{\"indicator\":\"PCT_RANGE\",\"low_pct\":-2,\"high_pct\":5,\"direction\":\"up\"}");
        assertTrue(OM.readTree(up).path("direction").asText().equals("up"));
        String down = RuleConditionValidator.canonicalize("INDICATOR",
                "{\"indicator\":\"PCT_RANGE\",\"low_pct\":-5,\"high_pct\":2,\"direction\":\"down\"}");
        assertTrue(OM.readTree(down).path("direction").asText().equals("down"));
    }

    @Test
    void amplitudeIndicatorRequiresGreaterOpAndValueInRange() throws Exception {
        JsonNode ok = OM.readTree(RuleConditionValidator.canonicalize("INDICATOR",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":5.5}"));
        assertEquals("AMPLITUDE", ok.path("indicator").asText());
        assertEquals(">", ok.path("op").asText());
        assertEquals(5.5, ok.path("value").asDouble());
        assertEquals("AMPLITUDE", OM.readTree(RuleConditionValidator.canonicalize("INDICATOR",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":100}")).path("indicator").asText());

        for (String bad : new String[]{
                "{\"indicator\":\"AMPLITUDE\",\"op\":\"<\",\"value\":5}",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":0}",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":100.1}",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\"}"}) {
            assertThrows(IllegalArgumentException.class,
                    () -> RuleConditionValidator.canonicalize("INDICATOR", bad), bad);
        }
    }

    @Test
    void limitUpIndicatorSupportsOptionalThreshold() throws Exception {
        JsonNode bare = OM.readTree(RuleConditionValidator.canonicalize("INDICATOR",
                "{\"indicator\":\"LIMIT_UP\"}"));
        assertEquals("LIMIT_UP", bare.path("indicator").asText());
        assertFalse(bare.has("threshold"));

        JsonNode withTh = OM.readTree(RuleConditionValidator.canonicalize("INDICATOR",
                "{\"indicator\":\"LIMIT_UP\",\"threshold\":9.8}"));
        assertEquals("LIMIT_UP", withTh.path("indicator").asText());
        assertEquals(9.8, withTh.path("threshold").asDouble());
        assertFalse(withTh.has("st"));

        // value 是 threshold 的等价别名，规范输出统一为 threshold
        String viaValue = RuleConditionValidator.canonicalize("INDICATOR",
                "{\"indicator\":\"LIMIT_UP\",\"value\":19.8}");
        assertTrue(jsonEquals(OM.readTree(viaValue), OM.readTree(
                "{\"indicator\":\"LIMIT_UP\",\"threshold\":19.8}")), viaValue);
        // st 标记透传到规范化结果（Flink/RuleService 依赖它区分 ST 5% 阈值）
        JsonNode stTrue = OM.readTree(RuleConditionValidator.canonicalize("INDICATOR",
                "{\"indicator\":\"LIMIT_UP\",\"threshold\":4.8,\"st\":true}"));
        assertEquals(4.8, stTrue.path("threshold").asDouble());
        assertTrue(stTrue.path("st").asBoolean());
        JsonNode viaValueSt = OM.readTree(RuleConditionValidator.canonicalize("INDICATOR",
                "{\"indicator\":\"LIMIT_UP\",\"value\":4.8,\"st\":true}"));
        assertEquals(4.8, viaValueSt.path("threshold").asDouble());
        assertTrue(viaValueSt.path("st").asBoolean());
        // threshold 与 value 同时存在时必须一致
        JsonNode both = OM.readTree(RuleConditionValidator.canonicalize("INDICATOR",
                "{\"indicator\":\"LIMIT_UP\",\"threshold\":9.8,\"value\":9.8}"));
        assertEquals(9.8, both.path("threshold").asDouble());

        for (String bad : new String[]{
                "{\"indicator\":\"LIMIT_UP\",\"threshold\":0}",
                "{\"indicator\":\"LIMIT_UP\",\"threshold\":101}",
                "{\"indicator\":\"LIMIT_UP\",\"threshold\":\"9.8\"}",
                "{\"indicator\":\"LIMIT_UP\",\"value\":0}",
                "{\"indicator\":\"LIMIT_UP\",\"value\":101}",
                "{\"indicator\":\"LIMIT_UP\",\"value\":\"9.8\"}",
                "{\"indicator\":\"LIMIT_UP\",\"threshold\":9.8,\"value\":19.8}",
                "{\"indicator\":\"LIMIT_UP\",\"st\":\"true\"}"}) {
            assertThrows(IllegalArgumentException.class,
                    () -> RuleConditionValidator.canonicalize("INDICATOR", bad), bad);
        }
    }
}
