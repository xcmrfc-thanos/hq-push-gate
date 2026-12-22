package com.hqpush.biz.application;

import com.hqpush.biz.domain.AuditMapper;
import com.hqpush.biz.domain.UserMapper;
import com.hqpush.biz.domain.UserVipMapper;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;
import org.springframework.jdbc.core.JdbcTemplate;

import java.util.Date;
import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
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
        when(jdbc.update(anyString(), any(), any(), any(), any())).thenReturn(1);
        CommerceService svc = new CommerceService(vip, users, audit, cache, rl, jdbc);

        svc.bindWebhooks("uid-1", null, "", "feishu");
        verify(jdbc).update(contains("COALESCE(CAST(? AS text), dingtalk_webhook)"),
                isNull(), eq(""), eq("feishu"), eq("uid-1"));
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
    void maskWebhookBindingHidesSecretAndQueryToken() {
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
    void maskedWebhookEchoDoesNotOverwriteExistingBindings() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        JdbcTemplate jdbc = Mockito.mock(JdbcTemplate.class);
        when(jdbc.update(anyString(), any(), any(), any(), any())).thenReturn(1);
        CommerceService svc = new CommerceService(vip, Mockito.mock(UserMapper.class),
                Mockito.mock(AuditMapper.class), Mockito.mock(VipCache.class),
                Mockito.mock(RateLimiter.class), jdbc);

        svc.bindWebhooks("uid-1",
                "https://oapi.dingtalk.com/robot/send?access_token=***|***|关键词",
                "https://open.feishu.cn/open-apis/bot/v2/hook/***|***", null);

        verify(jdbc).update(contains("dingtalk_webhook"), isNull(), isNull(), isNull(), eq("uid-1"));
        verify(jdbc, never()).update(anyString(), contains("***"), any(), any(), any());
    }

    @Test
    void cacheHitPlanEchoesSavedChannelAndExpireTime() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        when(cache.planType("uid-1")).thenReturn("vip2");
        Date expire = new Date((System.currentTimeMillis() + 86_400_000L) / 1000 * 1000);
        com.hqpush.biz.domain.UserVip stored = new com.hqpush.biz.domain.UserVip();
        stored.setUserId("uid-1");
        stored.setPlanType("vip2");
        stored.setExpireTime(expire);
        stored.setChannelDefault("feishu");
        when(vip.findByUserId("uid-1")).thenReturn(stored);
        CommerceService svc = new CommerceService(vip, Mockito.mock(UserMapper.class),
                Mockito.mock(AuditMapper.class), cache, Mockito.mock(RateLimiter.class));

        com.hqpush.biz.domain.UserVip p = svc.planOf("uid-1");
        assertEquals("vip2", p.getPlanType());
        assertEquals("feishu", p.getChannelDefault());
        assertEquals(expire, p.getExpireTime());
        assertEquals(20, p.getH5MaxSub());
        assertEquals(100, p.getApiMaxSub());
        assertTrue(p.isAllowSms());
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
}
