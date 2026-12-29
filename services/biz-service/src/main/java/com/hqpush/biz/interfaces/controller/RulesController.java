package com.hqpush.biz.interfaces.controller;

import com.fasterxml.jackson.databind.JsonNode;
import com.hqpush.biz.application.RuleDryRunService;
import com.hqpush.biz.application.RuleService;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.interfaces.dto.ApiResult;
import com.hqpush.biz.interfaces.dto.RuleDtos;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PatchMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

import java.util.List;
import java.util.Map;

/**
 * 预警规则 CRUD、批量启停与规则试算接口（{@code /api/v1/rules}）。
 */
@RestController
@RequestMapping("/api/v1/rules")
public class RulesController {

    private final RuleService rules;
    private final RuleDryRunService dryRunService;

    public RulesController(RuleService rules, RuleDryRunService dryRunService) {
        this.rules = rules;
        this.dryRunService = dryRunService;
    }

    @GetMapping
    public Map<String, Object> list(@CurrentUserId String userId,
                                    @RequestParam(defaultValue = "200") int limit,
                                    @RequestParam(defaultValue = "0") int offset) {
        return ApiResult.ok(rules.list(userId, limit, offset));
    }

    @PostMapping
    public Map<String, Object> create(@CurrentUserId String userId,
                                      @RequestBody AlertRule rule) {
        return ApiResult.ok(rules.create(userId, rule));
    }

    @PutMapping("/{id}")
    public Map<String, Object> update(@CurrentUserId String userId,
                                      @PathVariable String id,
                                      @RequestBody AlertRule rule) {
        return ApiResult.ok(rules.update(userId, id, rule));
    }

    @PatchMapping("/{id}/status")
    public Map<String, Object> updateStatus(@CurrentUserId String userId,
                                            @PathVariable String id,
                                            @RequestBody RuleDtos.RuleStatusRequest body) {
        int status = (body == null || body.status() == null) ? 1 : body.status();
        return ApiResult.ok(rules.updateStatus(userId, id, status));
    }

    @DeleteMapping("/{id}")
    public Map<String, Object> delete(@CurrentUserId String userId,
                                      @PathVariable String id) {
        rules.delete(userId, id);
        return ApiResult.ok(Map.of());
    }

    @PostMapping("/dry-run")
    public Map<String, Object> dryRun(@CurrentUserId String userId,
                                      @RequestBody RuleDtos.DryRunRequest body) {
        if (body == null) {
            throw new BadRequestException("request body required");
        }
        JsonNode cond = body.condition();
        String conditionJson = (cond == null || cond.isNull() || cond.isMissingNode())
                ? null : (cond.isTextual() ? cond.asText() : cond.toString());
        return ApiResult.ok(dryRunService.dryRun(body.market(), body.symbol(), body.ruleType(), conditionJson));
    }

    @PostMapping("/batch-status")
    public Map<String, Object> batchStatus(@CurrentUserId String userId,
                                           @RequestBody RuleDtos.BatchRuleStatusRequest body) {
        if (body == null || body.status() == null) {
            throw new BadRequestException("status required (0 or 1)");
        }
        List<AlertRule> updated = rules.batchUpdateStatus(userId, body.ids(), body.status());
        return ApiResult.ok(Map.of("updated", updated.size(), "rules", updated));
    }
}
