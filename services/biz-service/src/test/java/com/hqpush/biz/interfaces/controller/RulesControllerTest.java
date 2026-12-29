package com.hqpush.biz.interfaces.controller;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.RuleDryRunService;
import com.hqpush.biz.application.RuleService;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.interfaces.dto.RuleDtos;
import org.junit.jupiter.api.Test;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/** RulesController 单测：分页 limit/offset 透传、dryRun 与 batchStatus DTO 校验。 */
class RulesControllerTest {

    private final ObjectMapper om = new ObjectMapper();

    @Test
    void listHonorsLimitAndOffsetAndDryRunDelegatesToDryRunService() throws Exception {
        RuleService rules = mock(RuleService.class);
        RuleDryRunService dryRun = mock(RuleDryRunService.class);
        when(rules.list("u-1", 50, 100)).thenReturn(List.of());
        when(dryRun.dryRun("A_SHARE", "600519", "PRICE_ABOVE", "{\"threshold\":1400}"))
                .thenReturn(Map.of("matched", true, "currentPrice", 1500.0));

        RulesController c = new RulesController(rules, dryRun);
        assertEquals(0, c.list("u-1", 50, 100).get("code"));
        verify(rules).list("u-1", 50, 100);

        Map<String, Object> dr = c.dryRun("u-1", new RuleDtos.DryRunRequest(
                "A_SHARE", "600519", "PRICE_ABOVE", om.readTree("{\"threshold\":1400}")));
        assertEquals(0, dr.get("code"));
        verify(dryRun).dryRun("A_SHARE", "600519", "PRICE_ABOVE", "{\"threshold\":1400}");
    }

    @Test
    void batchStatusRejectsMissingStatusAndDelegatesValidBatch() {
        RuleService rules = mock(RuleService.class);
        AlertRule r = new AlertRule();
        r.setId("rule-1");
        when(rules.batchUpdateStatus("u-1", List.of("rule-1", "rule-2"), 1)).thenReturn(List.of(r));

        RulesController c = new RulesController(rules, mock(RuleDryRunService.class));
        assertEquals(0, c.batchStatus("u-1", new RuleDtos.BatchRuleStatusRequest(
                List.of("rule-1", "rule-2"), 1)).get("code"));
        assertThrows(BadRequestException.class,
                () -> c.batchStatus("u-1", new RuleDtos.BatchRuleStatusRequest(List.of("rule-1"), null)));
    }
}
