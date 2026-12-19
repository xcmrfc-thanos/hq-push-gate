package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.AdminService;
import com.hqpush.biz.application.ApiResult;

import com.hqpush.biz.domain.AuditMapper;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.web.bind.annotation.*;

import java.util.List;
import java.util.Map;

/** 压测管理与链路观测（/api/v1/admin/*，docs/04 §6；内部令牌 + 边缘 JWT 双重防护）。 */
@RestController
@RequestMapping("/api/v1/admin")
public class AdminController {

    private final AdminService admin;
    private final AdminGuard guard;
    private final AuditMapper audit;
    private final boolean benchEnabled;

    public AdminController(AdminService admin, AdminGuard guard, AuditMapper audit,
                           @Value("${hq.bench.enabled:false}") boolean benchEnabled) {
        this.admin = admin;
        this.guard = guard;
        this.audit = audit;
        this.benchEnabled = benchEnabled;
    }

    private AdminGuard.Principal authenticate(String authorization, String internalToken) {
        return guard.requireAdmin(authorization, internalToken);
    }

    /** 模拟源调压（代理 hq-gateway 内部源；docs/04 §6 /admin/bench/tick-source）。 */
    @PostMapping("/bench/tick-source")
    public Map<String, Object> tickSource(@RequestHeader(value = "Authorization", required = false) String authorization,
                                          @RequestHeader(value = "X-Internal-Token", required = false) String token,
                                          @RequestBody Map<String, Double> body) {
        AdminGuard.Principal p = authenticate(authorization, token);
        if (!benchEnabled) {
            return ApiResult.err(40301, "bench disabled");
        }
        Double rate = body.get("rate");
        Map<String, Object> out = admin.tickSource(rate);
        audit.insert(p.operator(), "bench_tick_source", "gateway", "hq-gateway", "rate=" + rate);
        return out;
    }

    /** 批量造压测用户。 */
    @PostMapping("/bench/users")
    public Map<String, Object> users(@RequestHeader(value = "Authorization", required = false) String authorization,
                                     @RequestHeader(value = "X-Internal-Token", required = false) String token,
                                     @RequestBody Map<String, Integer> body) {
        AdminGuard.Principal p = authenticate(authorization, token);
        if (!benchEnabled) {
            return ApiResult.err(40301, "bench disabled");
        }
        int count = Math.min(Math.max(body.getOrDefault("count", 100), 1), 10000);
        List<String> ids = admin.createUsers(count);
        audit.insert(p.operator(), "bench_create_users", "user", "batch", "count=" + ids.size());
        return ApiResult.ok(Map.of("created", ids.size(), "ids", ids));
    }

    /** 批量造预警规则。 */
    @PostMapping("/bench/rules")
    public Map<String, Object> rules(@RequestHeader(value = "Authorization", required = false) String authorization,
                                     @RequestHeader(value = "X-Internal-Token", required = false) String token,
                                     @RequestBody Map<String, Object> body) {
        AdminGuard.Principal p = authenticate(authorization, token);
        if (!benchEnabled) {
            return ApiResult.err(40301, "bench disabled");
        }
        String userId = String.valueOf(body.get("userId"));
        int count = Math.min(Math.max((int) (Number) body.getOrDefault("count", 100), 1), 100000);
        int created = admin.createRules(userId, count);
        audit.insert(p.operator(), "bench_create_rules", "user", userId, "count=" + created);
        return ApiResult.ok(Map.of("created", created));
    }

    /** 链路观测汇总。 */
    @GetMapping("/metrics/overview")
    public Map<String, Object> overview(@RequestHeader(value = "Authorization", required = false) String authorization,
                                        @RequestHeader(value = "X-Internal-Token", required = false) String token)
            throws Exception {
        authenticate(authorization, token);
        return ApiResult.ok(admin.metricsOverview());
    }
}
