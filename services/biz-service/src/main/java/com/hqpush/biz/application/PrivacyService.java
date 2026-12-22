package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;

import javax.sql.DataSource;
import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * 账号数据导出与注销（docs/13 §四 合规与隐私）。
 * 覆盖 biz-service 所属业务表：user / alert_rule / outbox_event / watch_group(+item) /
 * user_vip / api_developer_config / open_usage_log / strategy_radar / radar_trigger_log /
 * user_webhook_endpoint / admin_audit_log（只读导出）。
 * notify / ai-query 侧数据经跨服务接口协调（见 docs/ops/compliance-privacy.md）。
 */
@Service
public class PrivacyService {

    private static final Logger log = LoggerFactory.getLogger(PrivacyService.class);
    private static final ObjectMapper OM = new ObjectMapper();

    private final JdbcTemplate jdbc;
    private final TokenService tokens;
    private final VipCache vipCache;
    private final AlertProxyService notifyClient;
    private final boolean notifyRequired;

    @Autowired
    public PrivacyService(DataSource dataSource, TokenService tokens, VipCache vipCache,
                          AlertProxyService notifyClient,
                          @Value("${hq.profile:dev}") String profile,
                          @Value("${hq.privacy.notify-required:}") String notifyRequiredOverride) {
        this(new JdbcTemplate(dataSource), tokens, vipCache, notifyClient,
                resolveNotifyRequired(profile, notifyRequiredOverride));
    }

    PrivacyService(JdbcTemplate jdbc, TokenService tokens, VipCache vipCache,
                   AlertProxyService notifyClient, boolean notifyRequired) {
        this.jdbc = jdbc;
        this.tokens = tokens;
        this.vipCache = vipCache;
        this.notifyClient = notifyClient;
        this.notifyRequired = notifyRequired;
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
                "SELECT id, username, email, phone, role, status, created_at FROM \"user\" WHERE id = ?",
                userId)));
        out.put("alert_rules", jdbc.queryForList(
                "SELECT id, market, symbol, rule_type, \"condition\"::text AS condition, cooldown_sec, status, version, "
                        + "channel_prefer, source, subscribe_key FROM alert_rule WHERE user_id = ? ORDER BY id",
                userId));
        out.put("watch_groups", jdbc.queryForList(
                "SELECT id, name, group_type, \"condition\"::text AS condition FROM watch_group WHERE user_id = ? ORDER BY id",
                userId));
        out.put("watch_group_items", jdbc.queryForList(
                "SELECT wgi.group_id, wgi.market, wgi.symbol, wgi.added_at "
                        + "FROM watch_group_item wgi JOIN watch_group wg ON wg.id = wgi.group_id "
                        + "WHERE wg.user_id = ? ORDER BY wgi.added_at",
                userId));
        out.put("user_vip", jdbc.queryForList(
                "SELECT user_id, plan_type, expire_time, h5_max_sub, api_max_sub, allow_sms, channel_default "
                        + "FROM user_vip WHERE user_id = ?",
                userId));
        out.put("webhook_endpoints", jdbc.queryForList(
                "SELECT id, name, endpoint_type, url, template_body, trading_hours_only, enabled, created_at "
                        + "FROM user_webhook_endpoint WHERE user_id = ? ORDER BY id",
                userId));
        out.put("developer_config", jdbc.queryForList(
                "SELECT user_id, access_key, push_mode, hook_url, created_at "
                        + "FROM api_developer_config WHERE user_id = ?",
                userId));
        out.put("open_usage_log", jdbc.queryForList(
                "SELECT l.id, l.access_key, l.path, l.status_code, l.latency_ms, l.created_at "
                        + "FROM open_usage_log l JOIN api_developer_config c ON c.access_key = l.access_key "
                        + "WHERE c.user_id = ? ORDER BY l.created_at DESC LIMIT 1000",
                userId));
        out.put("strategy_radars", jdbc.queryForList(
                "SELECT id, name, market, condition_json::text AS condition_json, filters_json::text AS filters_json, "
                        + "sort_by, interval_sec, channel_prefer, endpoint_ids_json::text AS endpoint_ids_json, "
                        + "trading_hours_only, cooldown_sec, status, last_run_at, last_hit_count, "
                        + "created_at FROM strategy_radar WHERE user_id = ? ORDER BY id",
                userId));
        out.put("radar_trigger_logs", jdbc.queryForList(
                "SELECT id, radar_id, event_type, symbols_json::text AS symbols_json, hit_count, channel, "
                        + "endpoint_id, endpoint_name, delivered, status_code, latency_ms, triggered_at "
                        + "FROM radar_trigger_log WHERE user_id = ? ORDER BY triggered_at DESC LIMIT 1000",
                userId));
        out.put("admin_audit_log", jdbc.queryForList(
                "SELECT operator, action, target_type, target_id, detail, created_at FROM admin_audit_log "
                        + "WHERE target_type = 'user' AND target_id = ? ORDER BY created_at DESC",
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
     * 账号注销：事务内删除该用户全部业务数据并吊销令牌/缓存。
     * admin_audit_log 作为管理员操作审计按合规保留（不删除，详见 docs/ops/compliance-privacy.md）。
     */
    @Transactional
    public Map<String, Object> deleteAccount(String userId) {
        Integer exists = jdbc.queryForObject(
                "SELECT COUNT(*) FROM \"user\" WHERE id = ?", Integer.class, userId);
        if (exists == null || exists == 0) {
            throw new RuleService.NotFoundException("account not found");
        }
        Map<String, Object> deleted = new LinkedHashMap<>();

        // 先清理 notify 侧数据（幂等）：prod 默认要求成功，失败则回滚本地事务不产生半删除状态
        try {
            Map<String, Object> notifyDeleted = notifyClient.deleteUserData(userId);
            deleted.put("notify", notifyDeleted);
        } catch (Exception e) {
            if (notifyRequired) {
                throw new PrivacyDependencyException("notify user-data deletion unavailable", e);
            }
            log.warn("notify user-data deletion unavailable (uid={}): {}", userId, e.getClass().getSimpleName());
            deleted.put("notify_error", "service unavailable");
        }

        List<Map<String, Object>> devs = jdbc.queryForList(
                "SELECT access_key FROM api_developer_config WHERE user_id = ?", userId);
        int openUsage = 0;
        for (Map<String, Object> dev : devs) {
            Object ak = dev.get("access_key");
            if (ak != null) {
                openUsage += jdbc.update("DELETE FROM open_usage_log WHERE access_key = ?", String.valueOf(ak));
            }
        }
        deleted.put("open_usage_log", openUsage);
        // 注销前先为全部活跃规则写 RULE_DELETE outbox 事件（Flink 广播状态同步撤销）；
        // 不再物理删除 outbox_event，避免 Flink 遗留孤儿规则。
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
                ObjectNode payload = OM.createObjectNode()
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
                                + "VALUES ('RULE', ?, 'RULE_DELETE', ?, CAST(? AS jsonb), 'PENDING', 0, NOW())",
                        ruleId, "rule:" + ruleId + ":v" + newVersion, payload.toString());
            }
        }
        deleted.put("outbox_event", outboxWrites);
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

        afterCommit(() -> {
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
        });
        return deleted;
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
