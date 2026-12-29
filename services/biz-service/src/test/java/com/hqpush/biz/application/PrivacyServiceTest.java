package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.DependencyUnavailableException;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.application.exception.UnauthorizedException;
import com.hqpush.biz.infrastructure.client.AlertProxyService;
import com.hqpush.biz.infrastructure.outbox.OutboxWriter;
import com.hqpush.biz.infrastructure.redis.VipCache;
import com.hqpush.biz.infrastructure.security.BCryptHash;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.support.SimpleTransactionStatus;

import java.util.Collection;
import java.util.List;
import java.util.Locale;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/**
 * PrivacyService 单测：无废弃 watch_group 查询、OutboxWriter 落盘、直接桶删（零 Redis KEYS）与有界异步补偿。
 */
class PrivacyServiceTest {

    private static final String UID = "01900000-0000-7000-8000-000000000042";

    private JdbcTemplate jdbc;
    private TokenService tokens;
    private VipCache vipCache;
    private AlertProxyService notify;
    private OutboxWriter outboxWriter;
    private StringRedisTemplate redis;
    private PrivacyService svc;

    @BeforeEach
    void setup() {
        jdbc = Mockito.mock(JdbcTemplate.class);
        tokens = Mockito.mock(TokenService.class);
        vipCache = Mockito.mock(VipCache.class);
        notify = Mockito.mock(AlertProxyService.class);
        outboxWriter = Mockito.mock(OutboxWriter.class);
        redis = Mockito.mock(StringRedisTemplate.class);
        svc = new PrivacyService(jdbc, tokens, vipCache, notify, outboxWriter, false, redis, Runnable::run);
    }

    @Test
    void exportOmitsWatchGroupAndBoundsEveryQueryWithLimit() {
        when(jdbc.queryForList(anyString(), any(Object[].class))).thenReturn(List.of());
        when(jdbc.queryForList(contains("FROM \"user\""), any(Object[].class)))
                .thenReturn(List.of(Map.of("id", UID, "username", "alice")));
        when(notify.exportUserData(UID)).thenReturn(Map.of("alert_records", List.of()));

        Map<String, Object> out = svc.exportUserData(UID);
        assertFalse(out.containsKey("watch_groups"));
        assertFalse(out.containsKey("watch_group_items"));
        assertTrue(out.containsKey("user"));
        assertTrue(out.containsKey("notify"));

        ArgumentCaptor<String> sqlCap = ArgumentCaptor.forClass(String.class);
        verify(jdbc, atLeastOnce()).queryForList(sqlCap.capture(), any(Object[].class));
        for (String sql : sqlCap.getAllValues()) {
            assertFalse(sql.contains("watch_group"), "dead watch_group query found: " + sql);
            assertFalse(sql.contains("hook_url"), "dead hook_url column found: " + sql);
            assertTrue(sql.toUpperCase(Locale.ROOT).contains("LIMIT"), "unbounded export query: " + sql);
        }

        PrivacyService strict = new PrivacyService(jdbc, tokens, vipCache, notify, outboxWriter, true, redis, Runnable::run);
        when(notify.exportUserData(UID)).thenThrow(new RuntimeException("notify down"));
        assertThrows(DependencyUnavailableException.class, () -> strict.exportUserData(UID));
    }

    private void stubDeleteHappyPath() {
        stubDeleteHappyPath(BCryptHash.of("rightpass"));
    }

    private void stubDeleteHappyPath(String passwordHash) {
        when(jdbc.queryForList(contains("SELECT username, phone, password_hash FROM \"user\""), eq(UID)))
                .thenReturn(List.of(Map.of("username", "Alice", "phone", "13800008000", "password_hash", passwordHash)));
        when(jdbc.queryForList(contains("SELECT access_key FROM api_developer_config"), eq(UID)))
                .thenReturn(List.of(Map.of("access_key", "ak_1")));
        when(jdbc.queryForList(contains("FROM alert_rule WHERE user_id = ? AND status = 1"), eq(UID)))
                .thenReturn(List.of(Map.of(
                        "id", "rule-5", "market", "A_SHARE", "symbol", "600519",
                        "rule_type", "PRICE_ABOVE", "condition", "{\"threshold\":1500.0}",
                        "cooldown_sec", 60, "version", 2)));
        when(outboxWriter.writeRuleDelete(any())).thenReturn(1);
        when(outboxWriter.writeUserDataDelete(UID)).thenReturn(1);
        when(jdbc.update(anyString(), any(Object[].class))).thenReturn(1);
        when(notify.deleteUserData(UID)).thenReturn(Map.of("deleted", Map.of()));
    }

    @Test
    void deleteAccountUsesOutboxWriterDirectBucketCleanupWithoutRedisKeys() {
        stubDeleteHappyPath();

        Map<String, Object> deleted = svc.deleteAccount(UID);
        assertEquals(1, deleted.get("user"));
        assertEquals(1, deleted.get("outbox_event"));
        assertEquals(1, deleted.get("user_data_delete_outbox"));
        assertFalse(deleted.containsKey("watch_group"));

        verify(outboxWriter).writeRuleDelete(argThat(r -> "rule-5".equals(r.getId()) && r.getVersion() == 3L));
        verify(outboxWriter).writeUserDataDelete(UID);
        verify(outboxWriter).markUserDataDeletePublished(UID);
        verify(notify).deleteUserData(UID);
        verify(tokens).revokeAllForUser(UID);
        verify(vipCache).evict(UID);
        verify(redis, never()).keys(anyString());

        @SuppressWarnings("unchecked")
        ArgumentCaptor<Collection<String>> keysCap = ArgumentCaptor.forClass(Collection.class);
        verify(redis).delete(keysCap.capture());
        Collection<String> cleaned = keysCap.getValue();
        assertTrue(cleaned.contains("auth:fail:alice"));
        assertTrue(cleaned.contains("auth:lock:alice"));
        assertTrue(cleaned.stream().anyMatch(k -> k.startsWith("rl:phone:13800008000:")));
    }

    @Test
    void deleteAccountVerifiesBcryptOutsideTxWithSingleUserSelectAndLeavesOutboxPendingOnNotifyFailure() {
        PlatformTransactionManager tx = Mockito.mock(PlatformTransactionManager.class);
        when(tx.getTransaction(any())).thenAnswer(inv -> new SimpleTransactionStatus());
        PrivacyService txSvc = new PrivacyService(jdbc, tokens, vipCache, notify, outboxWriter, false, redis, tx, Runnable::run);

        stubDeleteHappyPath();
        assertThrows(BadRequestException.class, () -> txSvc.deleteAccount(UID, " "));
        assertThrows(UnauthorizedException.class, () -> txSvc.deleteAccount(UID, "wrongpass"));
        verify(tx, never()).getTransaction(any());

        when(notify.deleteUserData(UID)).thenThrow(new RuntimeException("notify down"));
        assertDoesNotThrow(() -> txSvc.deleteAccount(UID, "rightpass"));
        verify(tx, times(1)).getTransaction(any());
        verify(jdbc, times(2)).queryForList(contains("SELECT username, phone, password_hash FROM \"user\""), eq(UID));
        verify(jdbc, never()).queryForObject(contains("COUNT(*)"), eq(Integer.class), anyString());
        verify(outboxWriter, never()).markUserDataDeletePublished(anyString());

        when(jdbc.queryForList(contains("SELECT username, phone, password_hash FROM \"user\""), eq("missing")))
                .thenReturn(List.of());
        assertThrows(NotFoundException.class, () -> txSvc.deleteAccount("missing"));
    }
}
