package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;

import javax.sql.DataSource;
import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.Executor;

/**
 * 账号数据导出与注销（docs/13 §四 合规与隐私）。
 * 覆盖 biz-service 所属业务表：user / alert_rule / outbox_event / watch_group(+item) /
 * user_vip / api_developer_config / open_usage_log / strategy_radar / radar_trigger_log /
 * user_webhook_endpoint / admin_audit_log（只读导出）。
 * notify / ai-query 侧数据经跨服务接口协调（见 docs/ops/compliance-privacy.md）。
 *
 * 注销采用「本地短事务提交 + afterCommit 异步补偿」：远端 notify HTTP 不再占用数据库事务，
 * 失败仅记录告警供补偿重试，避免跨服务长事务脑裂/锁表。
 */
@Service
public class PrivacyService {

    private static final Logger log = LoggerFactory.getLogger(PrivacyService.class);
    /** 导出长表安全上限，防止单账号历史数据拖垮内存/响应。 */
    private static final int EXPORT_LIMIT = 1000;

    /** 生产默认使用守护线程异步执行远端注销补偿；单测可通过构造注入同步 Executor 保持确定性。 */
    private static final Executor DEFAULT_ASYNC = task -> {
        Thread t = new Thread(task, "privacy-notify-compensation");
        t.setDaemon(true);
        t.start();
    };

    private final JdbcTemplate jdbc;
    private final TokenService tokens;
    private final VipCache vipCache;
    private final AlertProxyService notifyClient;
    private final boolean notifyRequired;
    private final ObjectMapper om;
    private final StringRedisTemplate redis;
    private final Executor asyncExecutor;

    @Autowired
    public PrivacyService(DataSource dataSource, TokenService tokens, VipCache vipCache,
                          AlertProxyService notifyClient, ObjectMapper objectMapper,
                          StringRedisTemplate redis,
                          @Value("${hq.profile:dev}") String profile,
                          @Value("${hq.privacy.notify-required:}") String notifyRequiredOverride) {
        this(new JdbcTemplate(dataSource), tokens, vipCache, notifyClient,
                resolveNotifyRequired(profile, notifyRequiredOverride),
                objectMapper == null ? new ObjectMapper() : objectMapper, redis, DEFAULT_ASYNC);
    }

    /** 兼容旧 6 参构造（无 ObjectMapper/Redis 注入）。 */
    public PrivacyService(DataSource dataSource, TokenService tokens, VipCache vipCache,
                          AlertProxyService notifyClient, String profile, String notifyRequiredOverride) {
        this(new JdbcTemplate(dataSource), tokens, vipCache, notifyClient,
                resolveNotifyRequired(profile, notifyRequiredOverride), new ObjectMapper(), null, DEFAULT_ASYNC);
    }

    /** 兼容旧单测构造（同步执行 afterCommit 补偿，避免异步竞态）。 */
    PrivacyService(JdbcTemplate jdbc, TokenService tokens, VipCache vipCache,
                   AlertProxyService notifyClient, boolean notifyRequired) {
        this(jdbc, tokens, vipCache, notifyClient, notifyRequired, new ObjectMapper(), null, Runnable::run);
    }

    PrivacyService(JdbcTemplate jdbc, TokenService tokens, VipCache vipCache,
                   AlertProxyService notifyClient, boolean notifyRequired,
                   ObjectMapper objectMapper, StringRedisTemplate redis, Executor asyncExecutor) {
        this.jdbc = jdbc;
        this.tokens = tokens;
        this.vipCache = vipCache;
        this.notifyClient = notifyClient;
        this.notifyRequired = notifyRequired;
        this.om = objectMapper == null ? new ObjectMapper() : objectMapper;
        this.redis = redis;
        this.asyncExecutor = asyncExecutor == null ? DEFAULT_ASYNC : asyncExecutor;
    }

    private static boolean resolveNotifyRequired(String profile, String override) {
        if (override != null && !override.isBlank()) {
            return Boolean.parseBoolean(override.trim());
        }
        return "prod".equals(profile);
    }

    /** 导出当前用户可移植数据（不含口令哈希与明文密钥；密文凭据仅返回掩码/元数据）。 */
    public Map<String, Object> exportUserData(String userId) {
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("exported_at", Instant.now().toString());
        out.put("user", first(jdbc.queryForList(
                "SELECT id, username, email, phone, role, status, created_at FROM \"user\" WHERE id = ? LIMIT 1",
                userId)));
        out.put("alert_rules", jdbc.queryForList(
                "SELECT id, market, symbol, rule_type, \"condition\"::text AS condition, cooldown_sec, status, version, "
                        + "channel_prefer, source, subscribe_key FROM alert_rule WHERE user_id = ? ORDER BY id LIMIT "
                        + EXPORT_LIMIT,
                userId));
        out.put("watch_groups", jdbc.queryForList(
                "SELECT id, name, group_type, \"condition\"::text AS condition FROM watch_group WHERE user_id = ? "
                        + "ORDER BY id LIMIT " + EXPORT_LIMIT,
                userId));
        out.put("watch_group_items", jdbc.queryForList(
                "SELECT wgi.group_id, wgi.market, wgi.symbol, wgi.added_at "
                        + "FROM watch_group_item wgi JOIN watch_group wg ON wg.id = wgi.group_id "
                        + "WHERE wg.user_id = ? ORDER BY wgi.added_at LIMIT " + EXPORT_LIMIT,
                userId));
        out.put("user_vip", jdbc.queryForList(
                "SELECT user_id, plan_type, expire_time, h5_max_sub, api_max_sub, allow_sms, channel_default "
                        + "FROM user_vip WHERE user_id = ? LIMIT 1",
                userId));
        out.put("webhook_endpoints", jdbc.queryForList(
                "SELECT id, name, endpoint_type, url, template_body, trading_hours_only, enabled, created_at "
                        + "FROM user_webhook_endpoint WHERE user_id = ? ORDER BY id LIMIT " + EXPORT_LIMIT,
                userId));
        out.put("developer_config", jdbc.queryForList(
                "SELECT user_id, access_key, push_mode, hook_url, created_at "
                        + "FROM api_developer_config WHERE user_id = ? LIMIT 1",
                userId));
        out.put("open_usage_log", jdbc.queryForList(
                "SELECT l.id, l.access_key, l.path, l.status_code, l.latency_ms, l.created_at "
                        + "FROM open_usage_log l JOIN api_developer_config c ON c.access_key = l.access_key "
                        + "WHERE c.user_id = ? ORDER BY l.created_at DESC LIMIT " + EXPORT_LIMIT,
                userId));
        out.put("strategy_radars", jdbc.queryForList(
                "SELECT id, name, market, condition_json::text AS condition_json, filters_json::text AS filters_json, "
                        + "sort_by, interval_sec, channel_prefer, endpoint_ids_json::text AS endpoint_ids_json, "
                        + "trading_hours_only, cooldown_sec, status, last_run_at, last_hit_count, "
                        + "created_at FROM strategy_radar WHERE user_id = ? ORDER BY id LIMIT " + EXPORT_LIMIT,
                userId));
        out.put("radar_trigger_logs", jdbc.queryForList(
                "SELECT id, radar_id, event_type, symbols_json::text AS symbols_json, hit_count, channel, "
                        + "endpoint_id, endpoint_name, delivered, status_code, latency_ms, triggered_at "
                        + "FROM radar_trigger_log WHERE user_id = ? ORDER BY triggered_at DESC LIMIT " + EXPORT_LIMIT,
                userId));
        out.put("admin_audit_log", jdbc.queryForList(
                "SELECT operator, action, target_type, target_id, detail, created_at FROM admin_audit_log "
                        + "WHERE target_type = 'user' AND target_id = ? ORDER BY created_at DESC LIMIT " + EXPORT_LIMIT,
                userId));
        // 跨服务：notify 侧用户数据（通知发送记录/告警投递记录）；ai-query 无 uid 关联持久化 PII
        try {
            out.put("notify", notifyClient.exportUserData(userId));
        } catch (Exception e) {
            if (notifyRequired) {
                throw new PrivacyDependencyException("notify user-data export unavailable", e);
            }
            log.warn("notify user-data export unavailable (uid={}): {}", userId, e.getClass().getSimpleName());
            out.put("notify_error", "service unavailable");
        }
        return out;
    }

    /**
     * 账号注销：本地短事务清理业务数据并吊销令牌/缓存。
     * 远端 notify 清理在事务提交后异步执行（失败仅告警供补偿重试，不再回滚已提交的本地注销）。
     * admin_audit_log 作为管理员操作审计按合规保留（不删除，详见 docs/ops/compliance-privacy.md）。
     */
    @Transactional
    public Map<String, Object> deleteAccount(String userId) {
        return doDeleteAccount(userId);
    }

    /** 带当前密码校验的注销入口（面向用户自助删除账号）。 */
    @Transactional
    public Map<String, Object> deleteAccount(String userId, String currentPassword) {
        verifyCurrentPassword(userId, currentPassword);
        return doDeleteAccount(userId);
    }

    private void verifyCurrentPassword(String userId, String currentPassword) {
        if (currentPassword == null || currentPassword.isBlank()) {
            throw new RuleService.BadRequestException("current password required");
        }
        List<Map<String, Object>> rows = jdbc.queryForList(
                "SELECT password_hash FROM \"user\" WHERE id = ? LIMIT 1", userId);
        if (rows == null || rows.isEmpty()) {
            throw new RuleService.NotFoundException("account not found");
        }
        Object hash = rows.get(0).get("password_hash");
        if (hash == null || !BCryptHash.verify(currentPassword, String.valueOf(hash))) {
            throw new AuthService.UnauthorizedException("invalid current password");
        }
    }

    private Map<String, Object> doDeleteAccount(String userId) {
        Integer exists = jdbc.queryForObject(
                "SELECT COUNT(*) FROM \"user\" WHERE id = ?", Integer.class, userId);
        if (exists == null || exists == 0) {
            throw new RuleService.NotFoundException("account not found");
        }
        Map<String, Object> deleted = new LinkedHashMap<>();

        // 记录 username/phone 用于事务提交后清理 Redis 残留键（登录失败计数/锁定/手机号限流）
        String username = null;
        String phone = null;
        List<Map<String, Object>> accountRows = jdbc.queryForList(
                "SELECT username, phone FROM \"user\" WHERE id = ? LIMIT 1", userId);
        if (accountRows != null && !accountRows.isEmpty()) {
            Map<String, Object> row = accountRows.get(0);
            if (row != null) {
                username = row.get("username") == null ? null : String.valueOf(row.get("username"));
                phone = row.get("phone") == null ? null : String.valueOf(row.get("phone"));
            }
        }

        List<Map<String, Object>> devs = jdbc.queryForList(
                "SELECT access_key FROM api_developer_config WHERE user_id = ?", userId);
        int openUsage = 0;
        if (devs != null) {
            for (Map<String, Object> dev : devs) {
                Object ak = dev.get("access_key");
                if (ak != null) {
                    openUsage += jdbc.update("DELETE FROM open_usage_log WHERE access_key = ?", String.valueOf(ak));
                }
            }
        }
        deleted.put("open_usage_log", openUsage);
        // 注销前先为全部活跃规则写 RULE_DELETE outbox 事件（Flink 广播状态同步撤销）；
        // 不再物理删除 outbox_event，避免 Flink 遗留孤儿规则；event_key 幂等防重复事件。
        List<Map<String, Object>> activeRules = jdbc.queryForList(
                "SELECT id::text AS id, market, symbol, COALESCE(rule_type, '') AS rule_type, "
                        + "COALESCE(\"condition\"::text, '{}') AS condition, COALESCE(cooldown_sec, 60) AS cooldown_sec, "
                        + "COALESCE(version, 1) AS version FROM alert_rule WHERE user_id = ? AND status = 1",
                userId);
        int outboxWrites = 0;
        if (activeRules != null) {
            for (Map<String, Object> r : activeRules) {
                String ruleId = String.valueOf(r.get("id"));
                String market = String.valueOf(r.get("market"));
                String symbol = String.valueOf(r.get("symbol"));
                String ruleType = String.valueOf(r.get("rule_type"));
                String condition = String.valueOf(r.get("condition"));
                int cooldown = ((Number) r.getOrDefault("cooldown_sec", 60)).intValue();
                long newVersion = ((Number) r.getOrDefault("version", 1)).longValue() + 1;
                ObjectNode payload = om.createObjectNode()
                        .put("ruleId", ruleId)
                        .put("version", newVersion)
                        .put("op", "DELETE")
                        .put("market", market)
                        .put("symbol", symbol)
                        .put("ruleType", ruleType)
                        .put("condition", condition)
                        .put("cooldownSec", cooldown);
                outboxWrites += jdbc.update(
                        "INSERT INTO outbox_event (aggregate_type, aggregate_id, event_type, event_key, payload, "
                                + "status, retry_count, next_retry_at) "
                                + "VALUES ('RULE', ?, 'RULE_DELETE', ?, CAST(? AS jsonb), 'PENDING', 0, NOW()) "
                                + "ON CONFLICT (event_key) DO NOTHING",
                        ruleId, "rule:" + ruleId + ":v" + newVersion, payload.toString());
            }
        }
        deleted.put("outbox_event", outboxWrites);
        // 注销跨服务补偿持久 Outbox：本地事务内与删除同提交，notify 快速清理失败时由 outbox-publisher 重试。
        ObjectNode userDeletePayload = om.createObjectNode().put("user_id", userId);
        String userDeleteKey = "user-delete:" + userId;
        int userDeleteOutbox = jdbc.update(
                "INSERT INTO outbox_event (aggregate_type, aggregate_id, event_type, event_key, payload, "
                        + "status, retry_count, next_retry_at) "
                        + "VALUES ('USER', ?, 'USER_DATA_DELETE', ?, CAST(? AS jsonb), 'PENDING', 0, NOW()) "
                        + "ON CONFLICT (event_key) DO NOTHING",
                userId, userDeleteKey, userDeletePayload.toString());
        deleted.put("user_data_delete_outbox", userDeleteOutbox);
        deleted.put("radar_trigger_log", jdbc.update(
                "DELETE FROM radar_trigger_log WHERE user_id = ?", userId));
        deleted.put("strategy_radar", jdbc.update(
                "DELETE FROM strategy_radar WHERE user_id = ?", userId));
        deleted.put("alert_rule", jdbc.update(
                "DELETE FROM alert_rule WHERE user_id = ?", userId));
        deleted.put("watch_group_item", jdbc.update(
                "DELETE FROM watch_group_item WHERE group_id IN (SELECT id FROM watch_group WHERE user_id = ?)",
                userId));
        deleted.put("watch_group", jdbc.update(
                "DELETE FROM watch_group WHERE user_id = ?", userId));
        deleted.put("user_webhook_endpoint", jdbc.update(
                "DELETE FROM user_webhook_endpoint WHERE user_id = ?", userId));
        deleted.put("api_developer_config", jdbc.update(
                "DELETE FROM api_developer_config WHERE user_id = ?", userId));
        deleted.put("user_vip", jdbc.update(
                "DELETE FROM user_vip WHERE user_id = ?", userId));
        deleted.put("user", jdbc.update(
                "DELETE FROM \"user\" WHERE id = ?", userId));
        deleted.put("notify", "scheduled_after_commit");

        final String cleanupUsername = username;
        final String cleanupPhone = phone;
        afterCommit(() -> {
            // 跨服务补偿必须在本地事务提交后异步执行，失败仅告警供重试，不能再抛回导致脑裂
            scheduleAsync(() -> compensateNotifyDelete(userId));
            try {
                tokens.revokeAllForUser(userId);
            } catch (Exception e) {
                log.warn("revoke tokens after account deletion failed (uid={}): {}", userId, e.getClass().getSimpleName());
            }
            try {
                vipCache.evict(userId);
            } catch (Exception e) {
                log.warn("evict vip cache after account deletion failed (uid={}): {}", userId, e.getClass().getSimpleName());
            }
            cleanupRedisResidualKeys(cleanupUsername, cleanupPhone);
        });
        return deleted;
    }

    private void scheduleAsync(Runnable task) {
        try {
            asyncExecutor.execute(task);
        } catch (Exception e) {
            log.warn("schedule notify compensation failed, running inline: {}", e.getClass().getSimpleName());
            task.run();
        }
    }

    private void compensateNotifyDelete(String userId) {
        try {
            notifyClient.deleteUserData(userId);
            markUserDeleteOutboxPublished(userId);
        } catch (Exception e) {
            if (notifyRequired) {
                log.error("ALERT notify user-data deletion compensation failed (uid={}) retry required: {}",
                        userId, e.toString());
            } else {
                log.warn("notify user-data deletion compensation failed (uid={}): {}",
                        userId, e.getClass().getSimpleName());
            }
        }
    }

    /** 快速清理 notify 成功后直接将 USER_DATA_DELETE Outbox 标为已发布（失败则由 outbox-publisher 重试）。 */
    private void markUserDeleteOutboxPublished(String userId) {
        try {
            jdbc.update("UPDATE outbox_event SET status = 'PUBLISHED', published_at = NOW() "
                            + "WHERE event_key = ? AND event_type = 'USER_DATA_DELETE' AND status = 'PENDING'",
                    "user-delete:" + userId);
        } catch (Exception e) {
            log.warn("mark USER_DATA_DELETE outbox published failed, publisher will retry (uid={}): {}",
                    userId, e.getClass().getSimpleName());
        }
    }

    /** 清理该账号相关 Redis 残留键：登录失败/锁定与手机号限流计数器。 */
    private void cleanupRedisResidualKeys(String username, String phone) {
        if (redis == null) {
            return;
        }
        try {
            Set<String> keys = new LinkedHashSet<>();
            if (username != null && !username.isBlank()) {
                String raw = username.trim();
                String normalized = raw.toLowerCase(Locale.ROOT);
                for (String u : List.of(raw, normalized)) {
                    keys.add("auth:fail:" + u);
                    keys.add("auth:lock:" + u);
                }
            }
            if (phone != null && !phone.isBlank()) {
                String normalizedPhone = phone.trim().toLowerCase(Locale.ROOT);
                Set<String> phoneKeys = redis.keys("rl:phone:" + normalizedPhone + ":*");
                if (phoneKeys != null) {
                    keys.addAll(phoneKeys);
                }
            }
            if (!keys.isEmpty()) {
                redis.delete(keys);
            }
        } catch (Exception e) {
            log.warn("cleanup redis residual keys after account deletion failed: {}", e.getClass().getSimpleName());
        }
    }

    private static void afterCommit(Runnable action) {
        if (TransactionSynchronizationManager.isSynchronizationActive()) {
            TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
                @Override
                public void afterCommit() {
                    action.run();
                }
            });
        } else {
            action.run();
        }
    }

    private static Object first(List<Map<String, Object>> rows) {
        return rows == null || rows.isEmpty() ? null : rows.get(0);
    }
}
