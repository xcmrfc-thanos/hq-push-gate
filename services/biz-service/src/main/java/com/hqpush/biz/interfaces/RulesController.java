package com.hqpush.biz.interfaces;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.RuleService;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.domain.AlertRule;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.*;

import java.util.List;
import java.util.Map;

/** 预警规则 CRUD（/api/v1/rules，变更触发 outbox -> rule_bcast）。 */
@RestController
@RequestMapping("/api/v1/rules")
public class RulesController {

    private final RuleService rules;
    private final ObjectMapper om;

    public RulesController(RuleService rules) {
        this(rules, new ObjectMapper());
    }

    @Autowired
    public RulesController(RuleService rules, ObjectMapper om) {
        this.rules = rules;
        this.om = om == null ? new ObjectMapper() : om;
    }

    @GetMapping
    public Map<String, Object> list(@CurrentUserId String userId) {
        List<AlertRule> data = rules.list(userId);
        return ApiResult.ok(data);
    }

    @PostMapping
    public Map<String, Object> create(@CurrentUserId String userId,
                                      @RequestBody AlertRule rule) {
        return ApiResult.ok(rules.create(userId, rule));
    }

    @PutMapping("/{id}")
    public Map<String, Object> update(@CurrentUserId String userId,
                                      @PathVariable String id, @RequestBody AlertRule rule) {
        return ApiResult.ok(rules.update(userId, id, rule));
    }

    @PatchMapping("/{id}/status")
    public Map<String, Object> updateStatus(@CurrentUserId String userId,
                                            @PathVariable String id, @RequestBody Map<String, Integer> body) {
        return ApiResult.ok(rules.updateStatus(userId, id, body.getOrDefault("status", 1)));
    }

    @DeleteMapping("/{id}")
    public Map<String, Object> delete(@CurrentUserId String userId,
                                      @PathVariable String id) {
        rules.delete(userId, id);
        return ApiResult.ok(Map.of());
    }
}
