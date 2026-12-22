package com.hqpush.biz.application;

import com.hqpush.biz.domain.AuditMapper;
import com.hqpush.biz.domain.UserMapper;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.UserVipMapper;
import org.apache.ibatis.annotations.Insert;
import org.apache.ibatis.annotations.Select;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.support.SimpleTransactionStatus;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;

import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Date;
import java.util.List;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** 手机号/账号限频与格式校验接入。 */
class CommerceServiceTest {

    @Test
    void bindPhoneChecksAccountAndPhoneLimitsThenUpdates() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        UserMapper users = Mockito.mock(UserMapper.class);
        AuditMapper audit = Mockito.mock(AuditMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        RateLimiter rl = Mockito.mock(RateLimiter.class);
        CommerceService svc = new CommerceService(vip, users, audit, cache, rl);

        svc.bindPhone("uid-1", "13800138000");
        verify(rl).checkAccountAction("uid-1");
        verify(rl).checkPhone("13800138000");
        verify(users).updatePhone("uid-1", "13800138000");
    }

    @Test
    void invalidPhoneRejectedBeforeUpdate() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        UserMapper users = Mockito.mock(UserMapper.class);
        AuditMapper audit = Mockito.mock(AuditMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        RateLimiter rl = Mockito.mock(RateLimiter.class);
        CommerceService svc = new CommerceService(vip, users, audit, cache, rl);
        assertThrows(RuleService.BadRequestException.class, () -> svc.bindPhone("uid-1", "123"));
        verify(rl, never()).checkPhone(anyString());
        verify(users, never()).updatePhone(anyString(), anyString());
    }

    @Test
    void bindWebhooksNullLeavesFieldUnchangedAndEmptyClears() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        UserMapper users = Mockito.mock(UserMapper.class);
        AuditMapper audit = Mockito.mock(AuditMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        RateLimiter rl = Mockito.mock(RateLimiter.class);
        JdbcTemplate jdbc = Mockito.mock(JdbcTemplate.class);
        CommerceService svc = new CommerceService(vip, users, audit, cache, rl, jdbc);

        svc.bindWebhooks("uid-1", null, "", "feishu");
        verify(jdbc).update(argThat(sql -> sql.contains("INSERT INTO user_vip")
                        && sql.contains("ON CONFLICT (user_id) DO UPDATE")
                        && sql.contains("COALESCE(CAST(? AS text), user_vip.dingtalk_webhook)")),
                eq("uid-1"), eq("feishu"), isNull(), eq(""), isNull(), eq(""), eq("feishu"));
        verify(vip, never()).updateWebhooks(anyString(), anyString(), anyString(), anyString());
    }

    @Test
    void bindWebhooksRejectsInvalidChannelDefault() {
        CommerceService svc = new CommerceService(Mockito.mock(UserVipMapper.class),
                Mockito.mock(UserMapper.class), Mockito.mock(AuditMapper.class),
                Mockito.mock(VipCache.class), Mockito.mock(RateLimiter.class),
                Mockito.mock(JdbcTemplate.class));
        assertThrows(RuleService.BadRequestException.class,
                () -> svc.bindWebhooks("uid-1", null, null, "telegram"));
    }

    @Test
    void freeUserFirstBindWebhooksUpsertsRowInsteadOfSilentDrop() {
        JdbcTemplate jdbc = Mockito.mock(JdbcTemplate.class);
        CommerceService svc = new CommerceService(Mockito.mock(UserVipMapper.class),
                Mockito.mock(UserMapper.class), Mockito.mock(AuditMapper.class),
                Mockito.mock(VipCache.class), Mockito.mock(RateLimiter.class), jdbc);

        svc.bindWebhooks("uid-free",
                "https://oapi.dingtalk.com/robot/send?access_token=abc|secret|kw", null, "dd");

        verify(jdbc).update(argThat(sql -> sql.contains("INSERT INTO user_vip")
                        && sql.contains("ON CONFLICT (user_id) DO UPDATE SET")
                        && sql.contains("COALESCE(CAST(? AS text), 'email')")),
                eq("uid-free"), eq("dd"), anyString(), isNull(), anyString(), isNull(), eq("dd"));
    }

    @Test
    void mapperUpsertPreservesChannelDefaultAndWebhooksUseUpsertLimit() throws Exception {
        Insert upsert = UserVipMapper.class.getMethod("upsert", UserVip.class).getAnnotation(Insert.class);
        String upsertSql = String.join(" ", upsert.value());
        assertTrue(upsertSql.contains("ON CONFLICT (user_id)"));
        assertTrue(upsertSql.contains("user_vip.channel_default"));

        Insert webhooks = UserVipMapper.class.getMethod("updateWebhooks",
                String.class, String.class, String.class, String.class).getAnnotation(Insert.class);
        String webhookSql = String.join(" ", webhooks.value());
        assertTrue(webhookSql.contains("INSERT INTO user_vip"));
        assertTrue(webhookSql.contains("ON CONFLICT (user_id) DO UPDATE"));

        Select expired = UserVipMapper.class.getMethod("findExpired", Date.class).getAnnotation(Select.class);
        assertTrue(String.join(" ", expired.value()).contains("LIMIT 200"));
    }

    @Test
    void maskedWebhookBindingHidesSecretAndQueryToken() {
        String masked = CommerceService.maskWebhookBinding(
                "https://oapi.dingtalk.com/robot/send?access_token=real-token|real-secret|关键词");
        assertFalse(masked.contains("real-token"));
        assertFalse(masked.contains("real-secret"));
        assertTrue(masked.contains("access_token=***"));
        assertTrue(masked.contains("|***|关键词"));
        assertTrue(CommerceService.maskWebhookBinding("").isEmpty());
    }

    @Test
    void maskWebhookBindingHidesFeishuPathToken() {
        String masked = CommerceService.maskWebhookBinding(
                "https://open.feishu.cn/open-apis/bot/v2/hook/real-feishu-path-token|real-secret|关键词");
        assertFalse(masked.contains("real-feishu-path-token"));
        assertFalse(masked.contains("real-secret"));
        assertTrue(masked.contains("https://open.feishu.cn/open-apis/bot/v2/hook/***|***|关键词"));
    }

    @Test
    void decryptStoredWebhookIsPlaintextCompatibleAndDoesNotLeakCiphertext() {
        assertEquals("https://oapi.dingtalk.com/robot/send?access_token=t|s",
                CommerceService.decryptStoredWebhook("https://oapi.dingtalk.com/robot/send?access_token=t|s"));
        assertEquals("", CommerceService.decryptStoredWebhook(""));
        assertEquals("", CommerceService.decryptStoredWebhook("v1:k1:not-valid-ciphertext"));
    }

    @Test
    void maskedWebhookEchoDoesNotOverwriteExistingBindings() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        JdbcTemplate jdbc = Mockito.mock(JdbcTemplate.class);
        CommerceService svc = new CommerceService(vip, Mockito.mock(UserMapper.class),
                Mockito.mock(AuditMapper.class), Mockito.mock(VipCache.class),
                Mockito.mock(RateLimiter.class), jdbc);

        svc.bindWebhooks("uid-1",
                "https://oapi.dingtalk.com/robot/send?access_token=***|***|关键词",
                "https://open.feishu.cn/open-apis/bot/v2/hook/***|***", null);

        verify(jdbc).update(anyString(), eq("uid-1"), isNull(), isNull(), isNull(), isNull(), isNull(), isNull());
        verify(vip, never()).updateWebhooks(anyString(), any(), any(), any());
    }

    @Test
    void cacheHitPlanEchoesSavedChannelAndExpireTime() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        when(cache.planType("uid-1")).thenReturn("vip2");
        Date expire = new Date((System.currentTimeMillis() + 86_400_000L) / 1000 * 1000);
        UserVip stored = new UserVip();
        stored.setUserId("uid-1");
        stored.setPlanType("vip2");
        stored.setExpireTime(expire);
        stored.setChannelDefault("feishu");
        when(vip.findByUserId("uid-1")).thenReturn(stored);
        CommerceService svc = new CommerceService(vip, Mockito.mock(UserMapper.class),
                Mockito.mock(AuditMapper.class), cache, Mockito.mock(RateLimiter.class));

        UserVip p = svc.planOf("uid-1");
        assertEquals("vip2", p.getPlanType());
        assertEquals("feishu", p.getChannelDefault());
        assertEquals(expire, p.getExpireTime());
        assertEquals(20, p.getH5MaxSub());
        assertEquals(100, p.getApiMaxSub());
        assertTrue(p.isAllowSms());
        verify(cache).set("uid-1", "vip2", expire, "feishu");
    }

    @Test
    void fullCacheHitPlanDoesNotQueryPostgres() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        Date expire = new Date(1_900_000_000_123L);
        when(cache.get("uid-1")).thenReturn(new VipCache.CachedVip("vip3", "dd", expire));
        CommerceService svc = new CommerceService(vip, Mockito.mock(UserMapper.class),
                Mockito.mock(AuditMapper.class), cache, Mockito.mock(RateLimiter.class));

        UserVip p = svc.planOf("uid-1");
        assertEquals("vip3", p.getPlanType());
        assertEquals("dd", p.getChannelDefault());
        assertEquals(expire, p.getExpireTime());
        assertEquals(50, p.getH5MaxSub());
        assertEquals(300, p.getApiMaxSub());
        assertTrue(p.isAllowSms());
        verifyNoInteractions(vip);
    }

    @Test
    void grantPreservesExistingChannelDefaultAndWritesFullCache() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        AuditMapper audit = Mockito.mock(AuditMapper.class);
        UserVip existing = new UserVip();
        existing.setUserId("uid-1");
        existing.setChannelDefault("feishu");
        when(vip.findByUserId("uid-1")).thenReturn(existing);
        CommerceService svc = new CommerceService(vip, Mockito.mock(UserMapper.class),
                audit, cache, Mockito.mock(RateLimiter.class));
        Date expire = new Date(System.currentTimeMillis() + 86_400_000L);

        UserVip out = svc.grant("uid-1", "vip2", expire, "admin");
        assertEquals("feishu", out.getChannelDefault());
        assertEquals("vip2", out.getPlanType());
        verify(vip).upsert(argThat(v -> "feishu".equals(v.getChannelDefault())
                && "vip2".equals(v.getPlanType())
                && expire.equals(v.getExpireTime())));
        verify(cache).set("uid-1", "vip2", expire, "feishu");
        verify(audit).insert(eq("admin"), eq("grant_plan"), eq("user"), eq("uid-1"), anyString());
    }

    @Test
    void grantWritesCacheOnlyAfterCommit() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        AuditMapper audit = Mockito.mock(AuditMapper.class);
        CommerceService svc = new CommerceService(vip, Mockito.mock(UserMapper.class),
                audit, cache, Mockito.mock(RateLimiter.class));
        Date expire = new Date(System.currentTimeMillis() + 86_400_000L);

        TransactionSynchronizationManager.initSynchronization();
        try {
            svc.grant("uid-2", "vip1", expire, "admin");
            verify(cache, never()).set(anyString(), anyString(), any(Date.class), anyString());
            List<TransactionSynchronization> syncs = TransactionSynchronizationManager.getSynchronizations();
            assertEquals(1, syncs.size());
            syncs.get(0).afterCommit();
            verify(cache).set("uid-2", "vip1", expire, "email");
        } finally {
            TransactionSynchronizationManager.clearSynchronization();
        }
    }

    @Test
    void expireOverdueProcessesExpiredBatchAndPreservesChannel() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        AuditMapper audit = Mockito.mock(AuditMapper.class);
        UserVip stored = new UserVip();
        stored.setUserId("u1");
        stored.setChannelDefault("feishu");
        when(vip.findExpired(any(Date.class))).thenReturn(List.of("u1", "u2"));
        when(vip.findByUserId("u1")).thenReturn(stored);
        CommerceService svc = new CommerceService(vip, Mockito.mock(UserMapper.class),
                audit, cache, Mockito.mock(RateLimiter.class));

        assertEquals(2, svc.expireOverdue());
        verify(vip, times(1)).findExpired(any(Date.class));
        verify(vip, times(2)).upsert(any(UserVip.class));
        verify(vip).upsert(argThat(v -> "u1".equals(v.getUserId())
                && "free".equals(v.getPlanType())
                && "feishu".equals(v.getChannelDefault())
                && !v.isAllowSms()));
        verify(cache).set("u1", "free", null, "feishu");
        verify(cache).set("u2", "free", null, "email");
        verify(audit, times(2)).insert(eq("scheduler"), eq("expire_downgrade"), eq("user"),
                anyString(), eq("expire_time passed -> free"));
    }

    @Test
    void expireOverdueUsesIndependentShortTransactionPerUser() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        AuditMapper audit = Mockito.mock(AuditMapper.class);
        PlatformTransactionManager tx = Mockito.mock(PlatformTransactionManager.class);
        when(tx.getTransaction(any())).thenAnswer(inv -> new SimpleTransactionStatus());
        when(vip.findExpired(any(Date.class))).thenReturn(List.of("u1", "u2"));
        CommerceService svc = new CommerceService(vip, Mockito.mock(UserMapper.class),
                audit, cache, Mockito.mock(RateLimiter.class), null, "dev", tx);

        assertEquals(2, svc.expireOverdue());
        verify(tx, times(2)).getTransaction(any());
        verify(tx, times(2)).commit(any());
        verify(tx, never()).rollback(any());
        verify(audit, times(2)).insert(eq("scheduler"), eq("expire_downgrade"), eq("user"),
                anyString(), anyString());
    }

    @Test
    void maskedWebhookBindingsReadsPlanBindings() {
        JdbcTemplate jdbc = Mockito.mock(JdbcTemplate.class);
        when(jdbc.query(anyString(), any(org.springframework.jdbc.core.RowMapper.class), eq("uid-1")))
                .thenReturn(List.<String[]>of(new String[]{
                        "https://open.feishu.cn/hook/a|sk_live",
                        "https://oapi.dingtalk.com/robot/send?access_token=tok|sk_dd"
                }));
        CommerceService svc = new CommerceService(Mockito.mock(UserVipMapper.class),
                Mockito.mock(UserMapper.class), Mockito.mock(AuditMapper.class),
                Mockito.mock(VipCache.class), Mockito.mock(RateLimiter.class), jdbc);
        var out = svc.maskedWebhookBindings("uid-1");
        assertFalse(out.get("feishuWebhook").contains("sk_live"));
        assertTrue(out.get("feishuWebhook").contains("|***"));
        assertFalse(out.get("dingtalkWebhook").contains("tok"));
        assertFalse(out.get("dingtalkWebhook").contains("sk_dd"));
    }

    private static final String TEST_KEY_HEX =
            "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f";

    @Test
    void webhookCredentialsAreSecretBoxEncryptedBeforeStoreInConfiguredJvm() throws Exception {
        String classpath = System.getProperty("surefire.test.class.path");
        if (classpath == null || classpath.isBlank()) {
            classpath = System.getProperty("java.class.path");
        }
        Path javaBin = Path.of(System.getProperty("java.home"), "bin", "java");
        ProcessBuilder pb = new ProcessBuilder(javaBin.toString(), "-cp", classpath,
                WebhookCryptoChild.class.getName());
        pb.environment().put("HQ_MASTER_KEYS", "k1=" + TEST_KEY_HEX);
        pb.redirectErrorStream(true);
        Process proc = pb.start();
        boolean finished = proc.waitFor(30, TimeUnit.SECONDS);
        String output = new String(proc.getInputStream().readAllBytes(), StandardCharsets.UTF_8);
        if (!finished) {
            proc.destroyForcibly();
            fail("child JVM timed out: " + output);
        }
        assertEquals(0, proc.exitValue(), "child JVM failed:\n" + output);
        assertTrue(output.contains("WEBHOOK_CRYPTO_OK"), "child output missing marker:\n" + output);
    }

    /** 子 JVM 入口：注入测试主密钥后验证 bindWebhooks 落盘密文与读取解密闭环。 */
    public static class WebhookCryptoChild {
        public static void main(String[] args) {
            try {
                List<Object> captured = new ArrayList<>();
                JdbcTemplate jdbc = new JdbcTemplate() {
                    @Override
                    public int update(String sql, Object... updateArgs) {
                        captured.addAll(Arrays.asList(updateArgs));
                        return 1;
                    }
                };
                RateLimiter rl = new RateLimiter(null, 0, 0, 0);
                CommerceService svc = new CommerceService(null, null, null, null, rl, jdbc);
                String raw = "https://oapi.dingtalk.com/robot/send?access_token=tok|secret|kw";
                svc.bindWebhooks("uid-1", raw, null, null);
                String stored = (String) captured.get(2);
                if (stored == null || !stored.startsWith("v1:k1:")) {
                    throw new AssertionError("webhook not encrypted before store: " + stored);
                }
                if (stored.contains("secret")) {
                    throw new AssertionError("plaintext secret leaked in stored value");
                }
                if (!raw.equals(CommerceService.decryptStoredWebhook(stored))) {
                    throw new AssertionError("decrypt roundtrip mismatch");
                }
                System.out.println("WEBHOOK_CRYPTO_OK");
            } catch (Throwable t) {
                t.printStackTrace(System.out);
                System.exit(1);
            }
        }
    }
}
