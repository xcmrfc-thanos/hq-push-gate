package com.hqpush.biz.interfaces;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.RuleService;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.domain.AlertRule;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.*;

import java.util.ArrayList;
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

    /** 规则试跑：基于当前行情快照即时评估，不落库。 */
    @PostMapping("/dry-run")
    public Map<String, Object> dryRun(@CurrentUserId String userId,
                                      @RequestBody Map<String, Object> body) {
        String market = str(body.get("market"));
        String symbol = str(body.get("symbol"));
        String ruleType = str(body.get("ruleType"));
        Object cond = body.containsKey("condition") ? body.get("condition") : body.get("conditionJson");
        String conditionJson;
        if (cond == null) {
            conditionJson = null;
        } else if (cond instanceof String s) {
            conditionJson = s;
        } else {
            try {
                conditionJson = om.writeValueAsString(cond);
            } catch (Exception e) {
                throw new RuleService.BadRequestException("condition is not valid JSON");
            }
        }
        return ApiResult.ok(rules.dryRun(market, symbol, ruleType, conditionJson));
    }

    /** 批量启停规则（单次上限 50，同一事务写 Outbox）。 */
    @PostMapping("/batch-status")
    public Map<String, Object> batchStatus(@CurrentUserId String userId,
                                           @RequestBody Map<String, Object> body) {
        List<String> ids = asStringList(body.get("ids"));
        Object rawStatus = body.get("status");
        Integer status = null;
        if (rawStatus instanceof Number n) {
            status = n.intValue();
        } else if (rawStatus instanceof String s && !s.isBlank()) {
            try {
                status = Integer.parseInt(s.trim());
            } catch (NumberFormatException ignored) {
                status = null;
            }
        }
        if (status == null) {
            throw new RuleService.BadRequestException("status required (0 or 1)");
        }
        List<AlertRule> updated = rules.batchUpdateStatus(userId, ids, status);
        return ApiResult.ok(Map.of("updated", updated.size(), "rules", updated));
    }

    private static List<String> asStringList(Object o) {
        if (!(o instanceof List<?> list)) {
            return List.of();
        }
        List<String> out = new ArrayList<>();
        for (Object item : list) {
            if (item != null) {
                out.add(String.valueOf(item));
            }
        }
        return out;
    }

    private static String str(Object o) {
        return o == null ? null : String.valueOf(o);
    }
}
