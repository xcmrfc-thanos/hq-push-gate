package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import org.springframework.beans.factory.annotation.Qualifier;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Service;
import org.springframework.web.client.RestClient;

import javax.sql.DataSource;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.UUID;

/**
 * 压测管理（/api/v1/admin/bench/* 与 /admin/metrics/overview，docs/04 §6）。
 * 鉴权：APISIX 边缘 JWT 之外再校验 X-Internal-Token（与 ws-gateway/notify 同一口径）。
 * SQL 全参数绑定（batchUpdate %s 占位）。
 */
@Service
public class AdminService {

    private final RestClient gateway;
    private final InternalTokenService internalTokens;
    private final JdbcTemplate jdbc;
    private final RestClient ck;
    private final ObjectMapper objectMapper;

    public AdminService(@Qualifier("gatewayRestClient") RestClient gateway,
                        InternalTokenService internalTokens,
                        DataSource dataSource,
                        @Qualifier("ckRestClient") RestClient ck,
                        ObjectMapper objectMapper) {
        this.gateway = gateway;
        this.internalTokens = internalTokens;
        this.jdbc = new JdbcTemplate(dataSource);
        this.ck = ck;
        this.objectMapper = objectMapper;
    }

    /** 校验内部令牌（恒时比较，兼容轮换期旧令牌）。 */
    public boolean tokenOk(String token) {
        return internalTokens.matches(token);
    }

    /** 模拟源调压：代理 hq-gateway /internal/bench/tick-source。 */
    @SuppressWarnings("unchecked")
    public Map<String, Object> tickSource(Double rate) {
        return gateway.post().uri("/internal/bench/tick-source")
                .header("X-Internal-Token", internalTokens.current())
                .body(Map.of("rate", rate == null ? 0 : rate))
                .retrieve()
                .body(Map.class);
    }

    /** 批量造压测用户：主键 UUIDv7 由数据库默认生成，逐行 RETURNING 回读（压测管理面低 QPS）。 */
    public List<String> createUsers(int count) {
        String password = "Bx-" + UUID.randomUUID();
        String hash = BCryptHash.of(password);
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

    /** 批量造预警规则；主键 UUIDv7 由数据库默认生成。 */
    public int createRules(String userId, int count) {
        String cond = "{\"type\":\"PRICE_ABOVE\",\"threshold\":%f}";
        List<Object[]> rows = new ArrayList<>(count);
        for (int i = 0; i < count; i++) {
            double threshold = 10 + (i % 90) + (i % 100) / 100.0;
            rows.add(new Object[]{
                    userId, "A_SHARE", "600000", "PRICE_ABOVE",
                    String.format(cond, threshold), 60, 1, 1L});
        }
        jdbc.batchUpdate(
                "INSERT INTO alert_rule (user_id, market, symbol, rule_type, \"condition\","
                        + " cooldown_sec, status, version) VALUES (?, ?, ?, ?, CAST(? AS jsonb), ?, ?, ?)",
                rows);
        return count;
    }

    /** 链路观测汇总：CK 近 60s tick / 24h K线 + PostgreSQL 用户与规则数。 */
    public Map<String, Object> metricsOverview() throws Exception {
        long ticks1m = ckCount("SELECT count() AS c FROM tick_local WHERE ts_ms >= {lo:Int64} FORMAT JSON",
                Map.of("lo", System.currentTimeMillis() - 60_000));
        long klines24h = ckCount(
                "SELECT count() AS c FROM kline_local WHERE begin_ts >= {lo:Int64} FORMAT JSON",
                Map.of("lo", System.currentTimeMillis() - 24 * 3600_000L));
        Long users = jdbc.queryForObject("SELECT COUNT(*) FROM \"user\"", Long.class);
        Long rules = jdbc.queryForObject("SELECT COUNT(*) FROM alert_rule WHERE status = 1", Long.class);
        return Map.of(
                "ticks_per_min", ticks1m,
                "klines_24h", klines24h,
                "users", users == null ? 0 : users,
                "rules_active", rules == null ? 0 : rules);
    }

    private long ckCount(String sql, Map<String, Object> params) {
        StringBuilder qs = new StringBuilder("query=").append(encode(sql));
        params.forEach((k, v) -> qs.append("&param_").append(k).append("=").append(v));
        String body;
        try {
            body = ck.get()
                    .uri(java.net.URI.create("/?" + qs))
                    .retrieve().body(String.class);
            var root = objectMapper.readTree(body == null ? "[]" : body);
            return root.path("data").path(0).path("c").asLong(0);
        } catch (Exception e) {
            return 0;
        }
    }

    private String encode(String s) {
        return java.net.URLEncoder.encode(s, java.nio.charset.StandardCharsets.UTF_8);
    }
}
