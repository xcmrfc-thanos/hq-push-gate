package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.AdminService;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.infrastructure.persistence.AuditMapper;
import com.hqpush.biz.interfaces.dto.AdminDtos;
import com.hqpush.biz.interfaces.dto.ApiResult;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestHeader;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

import java.util.List;
import java.util.Map;

/**
 * 运维管理与压测控制接口（{@code /api/v1/admin/*}，需管理员 JWT 或 {@code X-Internal-Token}）。
 */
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

    private static ResponseEntity<Map<String, Object>> forbiddenBenchDisabled() {
        return ResponseEntity.status(HttpStatus.FORBIDDEN)
                .body(ApiResult.err(40301, "bench disabled"));
    }

    @PostMapping("/bench/tick-source")
    public ResponseEntity<Map<String, Object>> tickSource(
            @RequestHeader(value = "Authorization", required = false) String authorization,
            @RequestHeader(value = "X-Internal-Token", required = false) String token,
            @RequestBody AdminDtos.TickSourceRequest body) {
        AdminGuard.Principal p = authenticate(authorization, token);
        if (!benchEnabled) {
            return forbiddenBenchDisabled();
        }
        Double rate = body == null ? null : body.rate();
        Map<String, Object> out = admin.tickSource(rate);
        audit.insert(p.operator(), "bench_tick_source", "gateway", "hq-gateway", "rate=" + rate);
        return ResponseEntity.ok(out);
    }

    /** 管理端用户分页治理列表（返回 {@code {items, total, limit, offset}}，PII 字段已脱敏）。 */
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

    @PostMapping("/bench/users")
    public ResponseEntity<Map<String, Object>> users(
            @RequestHeader(value = "Authorization", required = false) String authorization,
            @RequestHeader(value = "X-Internal-Token", required = false) String token,
            @RequestBody AdminDtos.BenchUsersRequest body) {
        AdminGuard.Principal p = authenticate(authorization, token);
        if (!benchEnabled) {
            return forbiddenBenchDisabled();
        }
        int raw = (body == null || body.count() == null) ? 100 : body.count();
        int count = Math.min(Math.max(raw, 1), 10000);
        List<String> ids = admin.createUsers(count);
        audit.insert(p.operator(), "bench_create_users", "user", "batch", "count=" + ids.size());
        return ResponseEntity.ok(ApiResult.ok(Map.of("created", ids.size(), "ids", ids)));
    }

    @PostMapping("/bench/rules")
    public ResponseEntity<Map<String, Object>> rules(
            @RequestHeader(value = "Authorization", required = false) String authorization,
            @RequestHeader(value = "X-Internal-Token", required = false) String token,
            @RequestBody AdminDtos.BenchRulesRequest body) {
        AdminGuard.Principal p = authenticate(authorization, token);
        if (!benchEnabled) {
            return forbiddenBenchDisabled();
        }
        if (body == null || body.userId() == null || body.userId().isBlank()) {
            throw new BadRequestException("userId required");
        }
        int raw = body.count() == null ? 100 : body.count();
        int count = Math.min(Math.max(raw, 1), 100000);
        int created = admin.createRules(body.userId(), count);
        audit.insert(p.operator(), "bench_create_rules", "user", body.userId(), "count=" + created);
        return ResponseEntity.ok(ApiResult.ok(Map.of("created", created)));
    }

    @GetMapping("/metrics/overview")
    public ResponseEntity<Map<String, Object>> overview(
            @RequestHeader(value = "Authorization", required = false) String authorization,
            @RequestHeader(value = "X-Internal-Token", required = false) String token) {
        authenticate(authorization, token);
        return ResponseEntity.ok(ApiResult.ok(admin.metricsOverview()));
    }
}
