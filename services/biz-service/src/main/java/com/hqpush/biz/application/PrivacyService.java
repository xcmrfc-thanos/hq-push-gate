package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.DependencyUnavailableException;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.application.exception.UnauthorizedException;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.infrastructure.client.AlertProxyService;
import com.hqpush.biz.infrastructure.outbox.OutboxWriter;
import com.hqpush.biz.infrastructure.redis.VipCache;
import com.hqpush.biz.infrastructure.security.BCryptHash;
import jakarta.annotation.PreDestroy;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Service;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.support.TransactionTemplate;

import javax.sql.DataSource;
import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ArrayBlockingQueue;
import java.util.concurrent.Executor;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.ThreadPoolExecutor;
import java.util.concurrent.TimeUnit;

/**
 * 账号数据合规导出与自助注销服务（参见 {@code docs/ops/security/compliance-privacy.md}）。
 *
 * <p>注销采用「本地短事务删除 + {@link OutboxWriter} 落盘 + 提交后有界线程池异步补偿」，
 * Redis 残留键通过 O(1) 精确桶删除清理，禁止全库扫描 {@code KEYS}。</p>
 */
@Service
public class PrivacyService {

    private static final Logger log = LoggerFactory.getLogger(PrivacyService.class);
    private static final int EXPORT_LIMIT = 1000;
    private static final long HOUR_MS = 3_600_000L;

    private final JdbcTemplate jdbc;
    private final TokenService tokens;
    private final VipCache vipCache;
    private final AlertProxyService notifyClient;
    private final OutboxWriter outboxWriter;
    private final boolean notifyRequired;
    private final StringRedisTemplate redis;
    private final TransactionTemplate txTemplate;
    private final Executor asyncExecutor;
    private final ExecutorService managedPool;

    @Autowired
    public PrivacyService(DataSource dataSource, TokenService tokens, VipCache vipCache,
                          AlertProxyService notifyClient, OutboxWriter outboxWriter,
                          StringRedisTemplate redis, PlatformTransactionManager txManager,
                          @Value("${hq.profile:dev}") String profile,
                          @Value("${hq.privacy.notify-required:}") String notifyRequiredOverride) {
        this.jdbc = new JdbcTemplate(dataSource);
        this.tokens = tokens;
        this.vipCache = vipCache;
        this.notifyClient = notifyClient;
        this.outboxWriter = outboxWriter;
        this.notifyRequired = resolveNotifyRequired(profile, notifyRequiredOverride);
        this.redis = redis;
        this.txTemplate = txManager == null ? null : new TransactionTemplate(txManager);
        this.managedPool = new ThreadPoolExecutor(
                2, 4, 60L, TimeUnit.SECONDS, new ArrayBlockingQueue<>(64),
                r -> { Thread t = new Thread(r, "privacy-notify-compensation"); t.setDaemon(true); return t; },
                new ThreadPoolExecutor.CallerRunsPolicy());
        this.asyncExecutor = this.managedPool;
    }

    /** 供单测注入同步执行器以保证提交后补偿行为确定性。 */
    PrivacyService(JdbcTemplate jdbc, TokenService tokens, VipCache vipCache,
                   AlertProxyService notifyClient, OutboxWriter outboxWriter,
                   boolean notifyRequired, StringRedisTemplate redis, Executor asyncExecutor) {
        this(jdbc, tokens, vipCache, notifyClient, outboxWriter, notifyRequired, redis, null, asyncExecutor);
    }

    PrivacyService(JdbcTemplate jdbc, TokenService tokens, VipCache vipCache,
                   AlertProxyService notifyClient, OutboxWriter outboxWriter,
                   boolean notifyRequired, StringRedisTemplate redis,
                   PlatformTransactionManager txManager, Executor asyncExecutor) {
        this.jdbc = jdbc;
        this.tokens = tokens;
        this.vipCache = vipCache;
        this.notifyClient = notifyClient;
        this.outboxWriter = outboxWriter;
        this.notifyRequired = notifyRequired;
        this.redis = redis;
        this.txTemplate = txManager == null ? null : new TransactionTemplate(txManager);
        this.managedPool = null;
        this.asyncExecutor = asyncExecutor;
    }

    @PreDestroy
    public void shutdown() {
        if (managedPool == null) return;
        managedPool.shutdown();
        try {
            if (!managedPool.awaitTermination(5, TimeUnit.SECONDS)) managedPool.shutdownNow();
        } catch (InterruptedException e) {
            managedPool.shutdownNow();
            Thread.currentThread().interrupt();
        }
    }

    /** 导出当前用户可移植个人数据（不含口令哈希与密文密钥）。 */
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
        out.put("user_vip", jdbc.queryForList(
                "SELECT user_id, plan_type, expire_time, h5_max_sub, api_max_sub, allow_sms, channel_default "
                        + "FROM user_vip WHERE user_id = ? LIMIT 1",
                userId));
        out.put("webhook_endpoints", jdbc.queryForList(
                "SELECT id, name, endpoint_type, url, template_body, trading_hours_only, enabled, created_at "
                        + "FROM user_webhook_endpoint WHERE user_id = ? ORDER BY id LIMIT " + EXPORT_LIMIT,
                userId));
        out.put("developer_config", jdbc.queryForList(
                "SELECT user_id, access_key, push_mode, created_at "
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
        try {
            out.put("notify", notifyClient.exportUserData(userId));
        } catch (Exception e) {
            if (notifyRequired) {
                throw new DependencyUnavailableException("notify user-data export unavailable", e);
            }
            log.warn("notify user-data export unavailable uid={}: {}", userId, e.getClass().getSimpleName());
            out.put("notify_error", "service unavailable");
        }
        return out;
    }

    /** 校验当前密码后执行账号注销（单次查 "user"，BCrypt 在事务外完成以防长事务占用连接池）。 */
    public Map<String, Object> deleteAccount(String userId, String currentPassword) {
        if (currentPassword == null || currentPassword.isBlank()) {
            throw new BadRequestException("current password required");
        }
        AccountSnapshot account = loadAccountOrThrow(userId);
        if (account.passwordHash() == null || !BCryptHash.verify(currentPassword, account.passwordHash())) {
            throw new UnauthorizedException("invalid current password");
        }
        return runDeleteInTx(userId, account.username(), account.phone());
    }

    /** 内部账号清理入口（无口令复核，供管理/合规流程调用）。 */
    public Map<String, Object> deleteAccount(String userId) {
        AccountSnapshot account = loadAccountOrThrow(userId);
        return runDeleteInTx(userId, account.username(), account.phone());
    }

    private record AccountSnapshot(String username, String phone, String passwordHash) {
    }

    private AccountSnapshot loadAccountOrThrow(String userId) {
        List<Map<String, Object>> rows = jdbc.queryForList(
                "SELECT username, phone, password_hash FROM \"user\" WHERE id = ? LIMIT 1", userId);
        if (rows == null || rows.isEmpty() || rows.get(0) == null) {
            throw new NotFoundException("account not found");
        }
        Map<String, Object> row = rows.get(0);
        return new AccountSnapshot(
                row.get("username") == null ? null : String.valueOf(row.get("username")),
                row.get("phone") == null ? null : String.valueOf(row.get("phone")),
                row.get("password_hash") == null ? null : String.valueOf(row.get("password_hash")));
    }

    private Map<String, Object> runDeleteInTx(String userId, String username, String phone) {
        if (txTemplate != null) {
            return txTemplate.execute(status -> doDeleteAccount(userId, username, phone));
        }
        return doDeleteAccount(userId, username, phone);
    }

    private Map<String, Object> doDeleteAccount(String userId, String username, String phone) {
        Map<String, Object> deleted = new LinkedHashMap<>();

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

        int outboxWrites = emitRuleDeleteOutbox(userId);
        deleted.put("outbox_event", outboxWrites);
        deleted.put("user_data_delete_outbox", outboxWriter.writeUserDataDelete(userId));
        deleted.put("radar_trigger_log", jdbc.update("DELETE FROM radar_trigger_log WHERE user_id = ?", userId));
        deleted.put("strategy_radar", jdbc.update("DELETE FROM strategy_radar WHERE user_id = ?", userId));
        deleted.put("alert_rule", jdbc.update("DELETE FROM alert_rule WHERE user_id = ?", userId));
        deleted.put("user_webhook_endpoint", jdbc.update("DELETE FROM user_webhook_endpoint WHERE user_id = ?", userId));
        deleted.put("api_developer_config", jdbc.update("DELETE FROM api_developer_config WHERE user_id = ?", userId));
        deleted.put("user_vip", jdbc.update("DELETE FROM user_vip WHERE user_id = ?", userId));
        int deletedUsers = jdbc.update("DELETE FROM \"user\" WHERE id = ?", userId);
        if (deletedUsers == 0) {
            throw new NotFoundException("account not found");
        }
        deleted.put("user", deletedUsers);
        deleted.put("notify", "scheduled_after_commit");

        TransactionHooks.afterCommit(() -> {
            scheduleAsync(() -> compensateNotifyDelete(userId));
            safeRun(() -> tokens.revokeAllForUser(userId), "revoke tokens", userId);
            safeRun(() -> vipCache.evict(userId), "evict vip cache", userId);
            cleanupRedisResidualKeys(username, phone);
        });
        return deleted;
    }

    private int emitRuleDeleteOutbox(String userId) {
        List<Map<String, Object>> activeRules = jdbc.queryForList(
                "SELECT id::text AS id, market, symbol, COALESCE(rule_type, '') AS rule_type, "
                        + "COALESCE(\"condition\"::text, '{}') AS condition, COALESCE(cooldown_sec, 60) AS cooldown_sec, "
                        + "COALESCE(version, 1) AS version FROM alert_rule WHERE user_id = ? AND status = 1",
                userId);
        int writes = 0;
        if (activeRules == null) {
            return 0;
        }
        for (Map<String, Object> r : activeRules) {
            AlertRule rule = new AlertRule();
            rule.setId(String.valueOf(r.get("id")));
            rule.setMarket(String.valueOf(r.get("market")));
            rule.setSymbol(String.valueOf(r.get("symbol")));
            rule.setRuleType(String.valueOf(r.get("rule_type")));
            rule.setCondition(String.valueOf(r.get("condition")));
            rule.setCooldownSec(((Number) r.getOrDefault("cooldown_sec", 60)).intValue());
            rule.setVersion(((Number) r.getOrDefault("version", 1)).longValue() + 1L);
            writes += outboxWriter.writeRuleDelete(rule);
        }
        return writes;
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
            safeRun(() -> outboxWriter.markUserDataDeletePublished(userId),
                    "mark USER_DATA_DELETE published", userId);
        } catch (Exception e) {
            if (notifyRequired) {
                log.error("notify user-data deletion compensation failed uid={} retry required: {}",
                        userId, e.toString());
            } else {
                log.warn("notify user-data deletion compensation failed uid={}: {}",
                        userId, e.getClass().getSimpleName());
            }
        }
    }

    /** 直接按确定性桶键删除 Redis 残留计数，杜绝阻塞式 {@code KEYS} 扫描。 */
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
                long hourBucket = System.currentTimeMillis() / HOUR_MS;
                keys.add("rl:phone:" + normalizedPhone + ":" + hourBucket);
                keys.add("rl:phone:" + normalizedPhone + ":" + (hourBucket - 1));
            }
            if (!keys.isEmpty()) {
                redis.delete(keys);
            }
        } catch (Exception e) {
            log.warn("cleanup redis residual keys failed: {}", e.getClass().getSimpleName());
        }
    }

    private static void safeRun(Runnable action, String op, String userId) {
        try {
            action.run();
        } catch (Exception e) {
            log.warn("{} failed uid={}: {}", op, userId, e.getClass().getSimpleName());
        }
    }

    private static boolean resolveNotifyRequired(String profile, String override) {
        return (override != null && !override.isBlank()) ? Boolean.parseBoolean(override.trim()) : "prod".equals(profile);
    }

    private static Object first(List<Map<String, Object>> rows) {
        return rows == null || rows.isEmpty() ? null : rows.get(0);
    }
}
