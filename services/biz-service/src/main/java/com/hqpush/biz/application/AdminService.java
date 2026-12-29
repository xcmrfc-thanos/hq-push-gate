package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.User;
import com.hqpush.biz.infrastructure.outbox.OutboxWriter;
import com.hqpush.biz.infrastructure.persistence.AlertRuleMapper;
import com.hqpush.biz.infrastructure.persistence.UserMapper;
import com.hqpush.biz.infrastructure.security.BCryptHash;
import com.hqpush.biz.infrastructure.security.InternalTokenService;
import org.springframework.beans.factory.annotation.Qualifier;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.web.client.RestClient;

import javax.sql.DataSource;
import java.net.URI;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Date;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.UUID;

/**
 * 运维管理与压测辅助服务：用户治理列表/启停、模拟行情调压、压测造数与链路观测汇总。
 */
@Service
public class AdminService {

    public record AdminUserSummary(String id, String username, String email, String phone,
                                   int status, Date createdAt) {
    }

    public record UserPage(List<AdminUserSummary> items, long total, int limit, int offset) {
    }

    private final RestClient gateway;
    private final InternalTokenService internalTokens;
    private final JdbcTemplate jdbc;
    private final RestClient ck;
    private final ObjectMapper objectMapper;
    private final UserMapper users;
    private final TokenService tokens;
    private final AlertRuleMapper alertRules;
    private final OutboxWriter outboxWriter;

    public AdminService(@Qualifier("gatewayRestClient") RestClient gateway,
                        InternalTokenService internalTokens,
                        DataSource dataSource,
                        @Qualifier("ckRestClient") RestClient ck,
                        ObjectMapper objectMapper,
                        UserMapper users,
                        TokenService tokens,
                        AlertRuleMapper alertRules,
                        OutboxWriter outboxWriter) {
        this.gateway = gateway;
        this.internalTokens = internalTokens;
        this.jdbc = new JdbcTemplate(dataSource);
        this.ck = ck;
        this.objectMapper = objectMapper;
        this.users = users;
        this.tokens = tokens;
        this.alertRules = alertRules;
        this.outboxWriter = outboxWriter;
    }

    /** 管理端用户分页查询：LIKE 通配符转义，邮箱与手机号脱敏，返回分页总数。 */
    public UserPage listUsers(String keyword, Integer status, int limit, int offset) {
        int safeLimit = Math.min(Math.max(limit, 1), 200);
        int safeOffset = Math.max(offset, 0);
        String pattern = null;
        if (keyword != null && !keyword.isBlank()) {
            pattern = "%" + QuoteService.escapeLike(keyword.trim()) + "%";
        }
        List<User> rows = users.listUsers(pattern, status, safeLimit, safeOffset);
        long total = users.countUsers(pattern, status);
        List<AdminUserSummary> items = new ArrayList<>(rows == null ? 0 : rows.size());
        if (rows != null) {
            for (User u : rows) {
                items.add(new AdminUserSummary(
                        u.getId(),
                        u.getUsername(),
                        PiiMasker.maskEmail(u.getEmail()),
                        PiiMasker.maskPhone(u.getPhone()),
                        u.getStatus(),
                        u.getCreatedAt()));
            }
        }
        return new UserPage(items, total, safeLimit, safeOffset);
    }

    /** 禁用账号并吊销全量令牌。 */
    public Map<String, Object> disableUser(String userId) {
        if (users.updateStatus(userId, 0) == 0) {
            throw new NotFoundException("user not found");
        }
        tokens.revokeAllForDisabled(userId);
        return Map.of("id", userId, "status", 0);
    }

    /** 启用账号并清理禁用墓碑。 */
    public Map<String, Object> enableUser(String userId) {
        if (users.updateStatus(userId, 1) == 0) {
            throw new NotFoundException("user not found");
        }
        tokens.clearDisabled(userId);
        return Map.of("id", userId, "status", 1);
    }

    @SuppressWarnings("unchecked")
    public Map<String, Object> tickSource(Double rate) {
        return gateway.post().uri("/internal/bench/tick-source")
                .header("X-Internal-Token", internalTokens.current())
                .body(Map.of("rate", rate == null ? 0 : rate))
                .retrieve()
                .body(Map.class);
    }

    /** 批量生成压测账号。 */
    public List<String> createUsers(int count) {
        String hash = BCryptHash.of("Bx-" + UUID.randomUUID());
        String batchId = Long.toHexString(System.currentTimeMillis());
        List<String> ids = new ArrayList<>(count);
        for (int i = 0; i < count; i++) {
            String id = jdbc.queryForObject(
                    "INSERT INTO \"user\" (username, password_hash, role, status) VALUES (?, ?, ?, ?) RETURNING id::text",
                    String.class, "bench_" + batchId + "_" + i, hash, "USER", 1);
            if (id != null) {
                ids.add(id);
            }
        }
        return ids;
    }

    /** 批量生成符合规范条件 Schema 的压测规则，并同事务写入 Outbox。 */
    @Transactional
    public int createRules(String userId, int count) {
        for (int i = 0; i < count; i++) {
            double threshold = 10 + (i % 90) + (i % 100) / 100.0;
            AlertRule rule = new AlertRule();
            rule.setUserId(userId);
            rule.setMarket("A_SHARE");
            rule.setSymbol("600000");
            rule.setRuleType("PRICE_ABOVE");
            rule.setCondition(String.format(Locale.ROOT, "{\"threshold\":%.2f}", threshold));
            rule.setCooldownSec(60);
            rule.setStatus(1);
            rule.setVersion(1L);
            rule.setSource("h5");
            alertRules.insert(rule);
            outboxWriter.writeRuleUpsert(rule);
        }
        return count;
    }

    /** 链路观测汇总：ClickHouse 近 1 分钟 tick / 24 小时 K 线与 PostgreSQL 账号/活跃规则数。 */
    public Map<String, Object> metricsOverview() {
        long ticks1m = ckCount("SELECT count() AS c FROM tick_local WHERE ts_ms >= {lo:Int64} FORMAT JSON",
                Map.of("lo", System.currentTimeMillis() - 60_000));
        long klines24h = ckCount(
                "SELECT count() AS c FROM kline_local WHERE begin_ts >= {lo:Int64} FORMAT JSON",
                Map.of("lo", System.currentTimeMillis() - 24 * 3600_000L));
        Long userCount = jdbc.queryForObject("SELECT COUNT(*) FROM \"user\"", Long.class);
        Long ruleCount = jdbc.queryForObject("SELECT COUNT(*) FROM alert_rule WHERE status = 1", Long.class);
        return Map.of(
                "ticks_per_min", ticks1m,
                "klines_24h", klines24h,
                "users", userCount == null ? 0L : userCount,
                "rules_active", ruleCount == null ? 0L : ruleCount);
    }

    private long ckCount(String sql, Map<String, Object> params) {
        StringBuilder qs = new StringBuilder("query=").append(encode(sql));
        params.forEach((k, v) -> qs.append("&param_").append(k).append("=").append(v));
        try {
            String body = ck.get()
                    .uri(URI.create("/?" + qs))
                    .retrieve()
                    .body(String.class);
            var root = objectMapper.readTree(body == null ? "[]" : body);
            return root.path("data").path(0).path("c").asLong(0);
        } catch (Exception e) {
            return 0L;
        }
    }

    private static String encode(String s) {
        return URLEncoder.encode(s, StandardCharsets.UTF_8);
    }
}
