package com.hqpush.biz.interfaces;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.RuleService;
import com.hqpush.biz.domain.AlertRule;
import org.junit.jupiter.api.Test;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class RulesControllerTest {

    @Test
    void dryRunDelegatesObjectConditionAsJson() {
        RuleService rules = mock(RuleService.class);
        when(rules.dryRun("A_SHARE", "600519", "PRICE_ABOVE", "{\"threshold\":1400}"))
                .thenReturn(Map.of("matched", true, "currentPrice", 1500.0));
        RulesController controller = new RulesController(rules, new ObjectMapper());
        Map<String, Object> resp = controller.dryRun("u-1", Map.of(
                "market", "A_SHARE",
                "symbol", "600519",
                "ruleType", "PRICE_ABOVE",
                "condition", Map.of("threshold", 1400)));
        assertEquals(0, resp.get("code"));
        @SuppressWarnings("unchecked")
        Map<String, Object> data = (Map<String, Object>) resp.get("data");
        assertEquals(true, data.get("matched"));
        verify(rules).dryRun("A_SHARE", "600519", "PRICE_ABOVE", "{\"threshold\":1400}");
    }

    @Test
    void batchStatusParsesIdsAndStatusAndRejectsMissingStatus() {
        RuleService rules = mock(RuleService.class);
        AlertRule r = new AlertRule();
        r.setId("rule-1");
        when(rules.batchUpdateStatus("u-1", List.of("rule-1", "rule-2"), 1))
                .thenReturn(List.of(r));
        RulesController controller = new RulesController(rules, new ObjectMapper());
        Map<String, Object> resp = controller.batchStatus("u-1",
                Map.of("ids", List.of("rule-1", "rule-2"), "status", 1));
        assertEquals(0, resp.get("code"));
        @SuppressWarnings("unchecked")
        Map<String, Object> data = (Map<String, Object>) resp.get("data");
        assertEquals(1, data.get("updated"));
        verify(rules).batchUpdateStatus("u-1", List.of("rule-1", "rule-2"), 1);

        assertThrows(RuleService.BadRequestException.class, () ->
                controller.batchStatus("u-1", Map.of("ids", List.of("rule-1"))));
    }
}
