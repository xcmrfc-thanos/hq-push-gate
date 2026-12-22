package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.AdminService;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.DeveloperService;
import com.hqpush.biz.application.WebhookEndpointService;
import com.hqpush.biz.domain.AuditMapper;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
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
    private final DeveloperService developers;
    private final WebhookEndpointService webhookEndpoints;
    private final boolean benchEnabled;

    public AdminController(AdminService admin, AdminGuard guard, AuditMapper audit,
                           DeveloperService developers, WebhookEndpointService webhookEndpoints,
                           @Value("${hq.bench.enabled:false}") boolean benchEnabled) {
        this.admin = admin;
        this.guard = guard;
        this.audit = audit;
        this.developers = developers;
        this.webhookEndpoints = webhookEndpoints;
        this.benchEnabled = benchEnabled;
    }

    private AdminGuard.Principal authenticate(String authorization, String internalToken) {
        return guard.requireAdmin(authorization, internalToken);
    }

    private static ResponseEntity<Map<String, Object>> forbiddenBenchDisabled() {
        return ResponseEntity.status(HttpStatus.FORBIDDEN)
                .body(ApiResult.err(40301, "bench disabled"));
    }

    /** 安全解析计数参数：兼容 JSON 数字各宽度与数字字符串，避免 (int) 强转 ClassCastException。 */
    private static int intValue(Object raw, int defaultValue) {
        if (raw instanceof Number n) {
            return n.intValue();
        }
        if (raw instanceof String s && !s.isBlank()) {
            try {
                return Integer.parseInt(s.trim());
            } catch (NumberFormatException ignored) {
                // fall through to default
            }
        }
        return defaultValue;
    }

    /** 模拟源调压（代理 hq-gateway 内部源；docs/04 §6 /admin/bench/tick-source）。 */
    @PostMapping("/bench/tick-source")
    public ResponseEntity<Map<String, Object>> tickSource(
            @RequestHeader(value = "Authorization", required = false) String authorization,
            @RequestHeader(value = "X-Internal-Token", required = false) String token,
            @RequestBody Map<String, Double> body) {
        AdminGuard.Principal p = authenticate(authorization, token);
        if (!benchEnabled) {
            return forbiddenBenchDisabled();
        }
        Double rate = body.get("rate");
        Map<String, Object> out = admin.tickSource(rate);
        audit.insert(p.operator(), "bench_tick_source", "gateway", "hq-gateway", "rate=" + rate);
        return ResponseEntity.ok(out);
    }

    /** 管理端用户治理列表（关键词/状态/分页）。 */
    @GetMapping("/users")
    public ResponseEntity<Map<String, Object>> listUsers(
            @RequestHeader(value = "Authorization", required = false) String authorization,
            @RequestHeader(value = "X-Internal-Token", required = false) String token,
            @RequestParam(value = "keyword", required = false) String keyword,
            @RequestParam(value = "status", required = false) Integer status,
            @RequestParam(value = "limit", defaultValue = "20") int limit,
            @RequestParam(value = "offset", defaultValue = "0") int offset) {
        authenticate(authorization, token);
        return ResponseEntity.ok(ApiResult.ok(admin.listUsers(keyword, status, limit, offset)));
    }

    /** 管理端禁用账号（status=0 + 吊销令牌/禁用墓碑 + 审计）。 */
    @PostMapping("/users/{id}/disable")
    public ResponseEntity<Map<String, Object>> disableUser(
            @RequestHeader(value = "Authorization", required = false) String authorization,
            @RequestHeader(value = "X-Internal-Token", required = false) String token,
            @PathVariable("id") String id) {
        AdminGuard.Principal p = authenticate(authorization, token);
        Map<String, Object> out = admin.disableUser(id);
        audit.insert(p.operator(), "disable_user", "user", id, "status=0");
        return ResponseEntity.ok(ApiResult.ok(out));
    }

    /** 管理端启用账号（status=1 + 清除禁用墓碑 + 审计）。 */
    @PostMapping("/users/{id}/enable")
    public ResponseEntity<Map<String, Object>> enableUser(
            @RequestHeader(value = "Authorization", required = false) String authorization,
            @RequestHeader(value = "X-Internal-Token", required = false) String token,
            @PathVariable("id") String id) {
        AdminGuard.Principal p = authenticate(authorization, token);
        Map<String, Object> out = admin.enableUser(id);
        audit.insert(p.operator(), "enable_user", "user", id, "status=1");
        return ResponseEntity.ok(ApiResult.ok(out));
    }

    /** 批量造压测用户。 */
    @PostMapping("/bench/users")
    public ResponseEntity<Map<String, Object>> users(
            @RequestHeader(value = "Authorization", required = false) String authorization,
            @RequestHeader(value = "X-Internal-Token", required = false) String token,
            @RequestBody Map<String, Integer> body) {
        AdminGuard.Principal p = authenticate(authorization, token);
        if (!benchEnabled) {
            return forbiddenBenchDisabled();
        }
        int count = Math.min(Math.max(body.getOrDefault("count", 100), 1), 10000);
        List<String> ids = admin.createUsers(count);
        audit.insert(p.operator(), "bench_create_users", "user", "batch", "count=" + ids.size());
        return ResponseEntity.ok(ApiResult.ok(Map.of("created", ids.size(), "ids", ids)));
    }

    /** 批量造预警规则。 */
    @PostMapping("/bench/rules")
    public ResponseEntity<Map<String, Object>> rules(
            @RequestHeader(value = "Authorization", required = false) String authorization,
            @RequestHeader(value = "X-Internal-Token", required = false) String token,
            @RequestBody Map<String, Object> body) {
        AdminGuard.Principal p = authenticate(authorization, token);
        if (!benchEnabled) {
            return forbiddenBenchDisabled();
        }
        String userId = String.valueOf(body.get("userId"));
        int count = Math.min(Math.max(intValue(body.get("count"), 100), 1), 100000);
        int created = admin.createRules(userId, count);
        audit.insert(p.operator(), "bench_create_rules", "user", userId, "count=" + created);
        return ResponseEntity.ok(ApiResult.ok(Map.of("created", created)));
    }

    /**
     * 存量明文密钥回填（api_developer_config.app_secret / user_webhook_endpoint.secret -> v1: 密文）。
     * notify 已拒绝 legacy 明文 app_secret，切换前需调用；幂等，返回各表更新行数。
     */
    @PostMapping("/secrets/backfill")
    public ResponseEntity<Map<String, Object>> backfillPlaintextSecrets(
            @RequestHeader(value = "Authorization", required = false) String authorization,
            @RequestHeader(value = "X-Internal-Token", required = false) String token) {
        AdminGuard.Principal p = authenticate(authorization, token);
        int devCount = developers.backfillPlaintextSecrets();
        int endpointCount = webhookEndpoints.backfillPlaintextSecrets();
        audit.insert(p.operator(), "backfill_plaintext_secrets", "secrets",
                "api_developer_config,user_webhook_endpoint",
                "developer=" + devCount + " endpoint=" + endpointCount);
        return ResponseEntity.ok(ApiResult.ok(Map.of("developer_config_updated", devCount,
                "webhook_endpoint_updated", endpointCount)));
    }

    /** 链路观测汇总。 */
    @GetMapping("/metrics/overview")
    public ResponseEntity<Map<String, Object>> overview(
            @RequestHeader(value = "Authorization", required = false) String authorization,
            @RequestHeader(value = "X-Internal-Token", required = false) String token)
            throws Exception {
        authenticate(authorization, token);
        return ResponseEntity.ok(ApiResult.ok(admin.metricsOverview()));
    }
}
