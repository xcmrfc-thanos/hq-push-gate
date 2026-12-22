package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;
import org.mockito.InOrder;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.jdbc.core.JdbcTemplate;

import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** 数据导出 + 注销：覆盖 biz 表删除、notify 事务后补偿、Redis 残留清理与导出上限。 */
class PrivacyServiceTest {

    private static final String UID = "01900000-0000-7000-8000-000000000042";
    private JdbcTemplate jdbc;
    private TokenService tokens;
    private VipCache vipCache;
    private AlertProxyService notify;
    private StringRedisTemplate redis;
    private PrivacyService svc;

    @BeforeEach
    void setup() {
        jdbc = Mockito.mock(JdbcTemplate.class);
        tokens = Mockito.mock(TokenService.class);
        vipCache = Mockito.mock(VipCache.class);
        notify = Mockito.mock(AlertProxyService.class);
        redis = Mockito.mock(StringRedisTemplate.class);
        svc = new PrivacyService(jdbc, tokens, vipCache, notify, false,
                new ObjectMapper(), redis, Runnable::run);
    }

    @Test
    void exportIncludesUserProfileAndAllBizTables() {
        when(jdbc.queryForList(anyString(), any(Object[].class))).thenReturn(List.of());
        when(jdbc.queryForList(contains("FROM \"user\""), any(Object[].class)))
                .thenReturn(List.of(Map.of("id", UID, "username", "alice")));
        when(notify.exportUserData(UID)).thenReturn(Map.of("notify_send_logs", List.of(), "alert_records", List.of()));

        Map<String, Object> out = svc.exportUserData(UID);
        assertTrue(out.containsKey("user"));
        assertTrue(out.containsKey("alert_rules"));
        assertTrue(out.containsKey("watch_groups"));
        assertTrue(out.containsKey("watch_group_items"));
        assertTrue(out.containsKey("user_vip"));
        assertTrue(out.containsKey("webhook_endpoints"));
        assertTrue(out.containsKey("developer_config"));
        assertTrue(out.containsKey("open_usage_log"));
        assertTrue(out.containsKey("strategy_radars"));
        assertTrue(out.containsKey("radar_trigger_logs"));
        assertTrue(out.containsKey("admin_audit_log"));
        assertTrue(out.containsKey("notify"));
        assertEquals(UID, ((Map<?, ?>) out.get("user")).get("id"));
        verify(jdbc).queryForList(contains("FROM alert_rule WHERE user_id"), eq(UID));
        verify(jdbc).queryForList(contains("FROM strategy_radar WHERE user_id"), eq(UID));
        verify(notify).exportUserData(UID);

        // 回归：JSONB 列必须 cast ::text，避免 PgJDBC PGobject 被 Jackson 序列化为 {type,value}
        ArgumentCaptor<String> sqlCap = ArgumentCaptor.forClass(String.class);
        verify(jdbc, atLeastOnce()).queryForList(sqlCap.capture(), any(Object[].class));
        var sqls = sqlCap.getAllValues();
        assertTrue(sqls.stream().anyMatch(q -> q.contains("FROM alert_rule") && q.contains("\"condition\"::text AS condition")));
        assertTrue(sqls.stream().anyMatch(q -> q.contains("FROM watch_group") && q.contains("\"condition\"::text AS condition")));
        assertTrue(sqls.stream().anyMatch(q -> q.contains("FROM strategy_radar")
                && q.contains("condition_json::text AS condition_json")
                && q.contains("filters_json::text AS filters_json")
                && q.contains("endpoint_ids_json::text AS endpoint_ids_json")));
        assertTrue(sqls.stream().anyMatch(q -> q.contains("FROM radar_trigger_log")
                && q.contains("symbols_json::text AS symbols_json")));
        // 安全上限：全部导出查询必须带 LIMIT，防止单账号历史数据无限膨胀
        assertTrue(sqls.stream().allMatch(q -> q.toUpperCase(Locale.ROOT).contains("LIMIT")),
                "all export queries must be bounded: " + sqls);
    }

    @Test
    void exportDegradesWhenNotifyUnavailableAndNotRequired() {
        when(jdbc.queryForList(anyString(), any(Object[].class))).thenReturn(List.of());
        when(notify.exportUserData(UID)).thenThrow(new RuntimeException("notify down"));
        Map<String, Object> out = svc.exportUserData(UID);
        assertEquals("service unavailable", out.get("notify_error"));
    }

    @Test
    void exportFailsClosedWhenNotifyRequired() {
        PrivacyService strict = new PrivacyService(jdbc, tokens, vipCache, notify, true,
                new ObjectMapper(), redis, Runnable::run);
        when(jdbc.queryForList(anyString(), any(Object[].class))).thenReturn(List.of());
        when(notify.exportUserData(UID)).thenThrow(new RuntimeException("notify down"));
        assertThrows(PrivacyDependencyException.class, () -> strict.exportUserData(UID));
    }

    private void stubDeleteHappyPath() {
        when(jdbc.queryForObject(contains("COUNT(*)"), eq(Integer.class), eq(UID))).thenReturn(1);
        when(jdbc.queryForList(contains("SELECT username, phone FROM \"user\""), eq(UID)))
                .thenReturn(List.of(Map.of("username", "Alice", "phone", "13800008000")));
        when(jdbc.queryForList(contains("SELECT access_key FROM api_developer_config"), eq(UID)))
                .thenReturn(List.of(Map.of("access_key", "ak_1")));
        when(jdbc.queryForList(contains("FROM alert_rule WHERE user_id = ? AND status = 1"), eq(UID)))
                .thenReturn(List.of(Map.of(
                        "id", "01900000-0000-7000-8000-000000000005",
                        "market", "A_SHARE",
                        "symbol", "600519",
                        "rule_type", "PRICE_ABOVE",
                        "condition", "{\"threshold\":1500.0}",
                        "cooldown_sec", 60,
                        "version", 2)));
        when(jdbc.update(anyString(), any(Object[].class))).thenReturn(1);
        when(notify.deleteUserData(UID)).thenReturn(Map.of("deleted", Map.of("notify_send_log", 2, "alert_record", 3)));
        when(redis.keys(anyString())).thenReturn(Set.of("rl:phone:13800008000:495000"));
    }

    @Test
    void deleteAccountRemovesAllUserRowsAndRevokesIdentity() {
        stubDeleteHappyPath();

        Map<String, Object> deleted = svc.deleteAccount(UID);
        assertEquals(1, deleted.get("user"));
        assertEquals(1, deleted.get("alert_rule"));
        assertEquals(1, deleted.get("open_usage_log"));
        assertEquals(1, deleted.get("outbox_event"));
        assertEquals(1, deleted.get("watch_group"));
        assertEquals(1, deleted.get("strategy_radar"));
        assertEquals(1, deleted.get("radar_trigger_log"));
        assertEquals(1, deleted.get("user_webhook_endpoint"));
        assertEquals(1, deleted.get("api_developer_config"));
        assertEquals(1, deleted.get("user_vip"));
        assertEquals("scheduled_after_commit", deleted.get("notify"));

        verify(notify).deleteUserData(UID);
        verify(jdbc).update(contains("DELETE FROM open_usage_log WHERE access_key"), eq("ak_1"));
        ArgumentCaptor<String> outboxSql = ArgumentCaptor.forClass(String.class);
        verify(jdbc).update(outboxSql.capture(),
                eq("01900000-0000-7000-8000-000000000005"),
                eq("rule:01900000-0000-7000-8000-000000000005:v3"),
                contains("\"op\":\"DELETE\""));
        assertTrue(outboxSql.getValue().contains("ON CONFLICT (event_key) DO NOTHING"), outboxSql.getValue());
        verify(jdbc, never()).update(contains("DELETE FROM outbox_event"), any(Object[].class));
        verify(jdbc).update(contains("DELETE FROM \"user\" WHERE id"), eq(UID));
        verify(tokens).revokeAllForUser(UID);
        verify(vipCache).evict(UID);

        // Redis 残留键清理：登录失败/锁定（原始 + 归一化用户名）与手机号限流
        @SuppressWarnings("unchecked")
        ArgumentCaptor<Collection<String>> keysCap = ArgumentCaptor.forClass(Collection.class);
        verify(redis).delete(keysCap.capture());
        Collection<String> cleaned = keysCap.getValue();
        assertTrue(cleaned.contains("auth:fail:alice"), cleaned.toString());
        assertTrue(cleaned.contains("auth:lock:alice"), cleaned.toString());
        assertTrue(cleaned.contains("auth:fail:Alice"), cleaned.toString());
        assertTrue(cleaned.contains("auth:lock:Alice"), cleaned.toString());
        assertTrue(cleaned.contains("rl:phone:13800008000:495000"), cleaned.toString());
    }

    @Test
    void deleteAccountRunsLocalDeletesBeforeNotifyCompensation() {
        stubDeleteHappyPath();
        Map<String, Object> deleted = svc.deleteAccount(UID);
        assertEquals(1, deleted.get("user"));

        InOrder order = inOrder(jdbc, notify);
        order.verify(jdbc).update(contains("DELETE FROM \"user\" WHERE id"), eq(UID));
        order.verify(notify).deleteUserData(UID);
    }

    @Test
    void deleteAccountSchedulesNotifyAfterCommitAsynchronously() {
        List<Runnable> queued = new ArrayList<>();
        PrivacyService asyncSvc = new PrivacyService(jdbc, tokens, vipCache, notify, false,
                new ObjectMapper(), redis, queued::add);
        stubDeleteHappyPath();

        Map<String, Object> deleted = asyncSvc.deleteAccount(UID);
        assertEquals(1, deleted.get("user"));
        // 本地短事务已完成，notify 仅入队等待事务提交后异步补偿
        verify(jdbc).update(contains("DELETE FROM \"user\" WHERE id"), eq(UID));
        verify(notify, never()).deleteUserData(UID);
        assertEquals(1, queued.size());
        queued.forEach(Runnable::run);
        verify(notify).deleteUserData(UID);
    }

    @Test
    void deleteAccountCompensationFailureIsAlertedNotRolledBack() {
        PrivacyService strict = new PrivacyService(jdbc, tokens, vipCache, notify, true,
                new ObjectMapper(), redis, Runnable::run);
        stubDeleteHappyPath();
        when(notify.deleteUserData(UID)).thenThrow(new RuntimeException("notify down"));

        Map<String, Object> deleted = assertDoesNotThrow(() -> strict.deleteAccount(UID));
        assertEquals(1, deleted.get("user"));
        assertEquals("scheduled_after_commit", deleted.get("notify"));
        verify(jdbc).update(contains("DELETE FROM \"user\" WHERE id"), eq(UID));
        verify(notify).deleteUserData(UID);
        verify(tokens).revokeAllForUser(UID);
    }

    @Test
    void deleteAccountDegradesWhenNotifyOptional() {
        stubDeleteHappyPath();
        when(notify.deleteUserData(UID)).thenThrow(new RuntimeException("notify down"));
        Map<String, Object> deleted = svc.deleteAccount(UID);
        assertEquals("scheduled_after_commit", deleted.get("notify"));
        assertEquals(1, deleted.get("user"));
        verify(notify).deleteUserData(UID);
    }

    @Test
    void deleteAccountRequiresCurrentPasswordAndRejectsWrongPassword() {
        when(jdbc.queryForList(contains("SELECT password_hash FROM"), eq(UID)))
                .thenReturn(List.of(Map.of("password_hash", BCryptHash.of("rightpass"))));

        assertThrows(RuleService.BadRequestException.class, () -> svc.deleteAccount(UID, " "));
        assertThrows(AuthService.UnauthorizedException.class, () -> svc.deleteAccount(UID, "wrongpass"));
        verify(jdbc, never()).update(anyString(), any(Object[].class));
        verify(notify, never()).deleteUserData(anyString());
    }

    @Test
    void deleteAccountWithCorrectPasswordPerformsDeletion() {
        when(jdbc.queryForList(contains("SELECT password_hash FROM"), eq(UID)))
                .thenReturn(List.of(Map.of("password_hash", BCryptHash.of("rightpass"))));
        stubDeleteHappyPath();
        Map<String, Object> deleted = svc.deleteAccount(UID, "rightpass");
        assertEquals(1, deleted.get("user"));
        verify(notify).deleteUserData(UID);
    }

    @Test
    void deleteAccountWritesUserDeleteOutboxAndMarksPublishedOnNotifySuccess() {
        stubDeleteHappyPath();

        Map<String, Object> deleted = svc.deleteAccount(UID);
        assertEquals(1, deleted.get("user_data_delete_outbox"));

        verify(jdbc).update(contains("INSERT INTO outbox_event"), eq(UID),
                eq("user-delete:" + UID), eq("{\"user_id\":\"" + UID + "\"}"));
        ArgumentCaptor<String> sqlCap = ArgumentCaptor.forClass(String.class);
        verify(jdbc).update(sqlCap.capture(), eq(UID), eq("user-delete:" + UID),
                eq("{\"user_id\":\"" + UID + "\"}"));
        String sql = sqlCap.getValue();
        assertTrue(sql.contains("'USER'"), sql);
        assertTrue(sql.contains("'USER_DATA_DELETE'"), sql);
        assertTrue(sql.contains("ON CONFLICT (event_key) DO NOTHING"), sql);
        verify(jdbc).update(contains("UPDATE outbox_event SET status = 'PUBLISHED'"),
                eq("user-delete:" + UID));
    }

    @Test
    void deleteAccountLeavesUserDeleteOutboxPendingWhenNotifyFails() {
        PrivacyService strict = new PrivacyService(jdbc, tokens, vipCache, notify, true,
                new ObjectMapper(), redis, Runnable::run);
        stubDeleteHappyPath();
        when(notify.deleteUserData(UID)).thenThrow(new RuntimeException("notify down"));

        assertDoesNotThrow(() -> strict.deleteAccount(UID));
        verify(jdbc).update(contains("INSERT INTO outbox_event"), eq(UID),
                eq("user-delete:" + UID), eq("{\"user_id\":\"" + UID + "\"}"));
        verify(jdbc, never()).update(contains("UPDATE outbox_event SET status = 'PUBLISHED'"),
                any(Object[].class));
    }

    @Test
    void deleteUnknownAccountRejected() {
        when(jdbc.queryForObject(contains("COUNT(*)"), eq(Integer.class), eq(UID))).thenReturn(0);
        assertThrows(RuleService.NotFoundException.class, () -> svc.deleteAccount(UID));
        verify(jdbc, never()).update(anyString(), any(Object[].class));
        verify(tokens, never()).revokeAllForUser(anyString());
    }
}
