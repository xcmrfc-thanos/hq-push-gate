package com.hqpush.biz.application;

import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;
import org.mockito.Mockito;
import org.springframework.jdbc.core.JdbcTemplate;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** 数据导出 + 注销：覆盖 biz 表删除、notify 内部端点聚合、令牌吊销与缓存清理。 */
class PrivacyServiceTest {

    private static final String UID = "01900000-0000-7000-8000-000000000042";
    private JdbcTemplate jdbc;
    private TokenService tokens;
    private VipCache vipCache;
    private AlertProxyService notify;
    private PrivacyService svc;

    @BeforeEach
    void setup() {
        jdbc = Mockito.mock(JdbcTemplate.class);
        tokens = Mockito.mock(TokenService.class);
        vipCache = Mockito.mock(VipCache.class);
        notify = Mockito.mock(AlertProxyService.class);
        svc = new PrivacyService(jdbc, tokens, vipCache, notify, false);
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
        PrivacyService strict = new PrivacyService(jdbc, tokens, vipCache, notify, true);
        when(jdbc.queryForList(anyString(), any(Object[].class))).thenReturn(List.of());
        when(notify.exportUserData(UID)).thenThrow(new RuntimeException("notify down"));
        assertThrows(PrivacyDependencyException.class, () -> strict.exportUserData(UID));
    }

    @Test
    void deleteAccountRemovesAllUserRowsAndRevokesIdentity() {
        when(jdbc.queryForObject(contains("COUNT(*)"), eq(Integer.class), eq(UID))).thenReturn(1);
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
        assertTrue(deleted.containsKey("notify"));
        verify(notify).deleteUserData(UID);
        verify(jdbc).update(contains("DELETE FROM open_usage_log WHERE access_key"), eq("ak_1"));
        verify(jdbc).update(contains("INSERT INTO outbox_event"),
                eq("01900000-0000-7000-8000-000000000005"),
                eq("rule:01900000-0000-7000-8000-000000000005:v3"),
                contains("\"op\":\"DELETE\""));
        verify(jdbc, never()).update(contains("DELETE FROM outbox_event"), any(Object[].class));
        verify(jdbc).update(contains("DELETE FROM \"user\" WHERE id"), eq(UID));
        verify(tokens).revokeAllForUser(UID);
        verify(vipCache).evict(UID);
    }

    @Test
    void deleteAccountFailsClosedBeforeLocalDeletesWhenNotifyRequired() {
        PrivacyService strict = new PrivacyService(jdbc, tokens, vipCache, notify, true);
        when(jdbc.queryForObject(contains("COUNT(*)"), eq(Integer.class), eq(UID))).thenReturn(1);
        when(notify.deleteUserData(UID)).thenThrow(new RuntimeException("notify down"));
        assertThrows(PrivacyDependencyException.class, () -> strict.deleteAccount(UID));
        verify(jdbc, never()).update(anyString(), any(Object[].class));
        verify(tokens, never()).revokeAllForUser(anyString());
    }

    @Test
    void deleteAccountDegradesWhenNotifyOptional() {
        when(jdbc.queryForObject(contains("COUNT(*)"), eq(Integer.class), eq(UID))).thenReturn(1);
        when(jdbc.queryForList(contains("SELECT access_key FROM api_developer_config"), eq(UID)))
                .thenReturn(List.of());
        when(jdbc.update(anyString(), any(Object[].class))).thenReturn(1);
        when(notify.deleteUserData(UID)).thenThrow(new RuntimeException("notify down"));
        Map<String, Object> deleted = svc.deleteAccount(UID);
        assertEquals("service unavailable", deleted.get("notify_error"));
        assertEquals(1, deleted.get("user"));
    }

    @Test
    void deleteUnknownAccountRejected() {
        when(jdbc.queryForObject(contains("COUNT(*)"), eq(Integer.class), eq(UID))).thenReturn(0);
        assertThrows(RuleService.NotFoundException.class, () -> svc.deleteAccount(UID));
        verify(jdbc, never()).update(anyString(), any(Object[].class));
        verify(tokens, never()).revokeAllForUser(anyString());
    }
}
