package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.CommerceService;
import com.hqpush.biz.domain.UserVip;
import org.junit.jupiter.api.Test;

import java.time.Instant;
import java.util.Date;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** 管理端发放：审计操作人取自已认证主体，忽略请求体中的 operator。 */
class CommerceControllerTest {

    @Test
    void grantUsesAuthenticatedPrincipalInsteadOfBodyOperator() {
        CommerceService commerce = mock(CommerceService.class);
        AdminGuard guard = mock(AdminGuard.class);
        CommerceController c = new CommerceController(commerce, guard);
        when(guard.requireAdmin("Bearer admin-token", null))
                .thenReturn(new AdminGuard.Principal("alice", "uid-admin", "ADMIN", false));
        UserVip vip = new UserVip();
        when(commerce.grant(eq("uid-user"), eq("vip1"), isNull(), eq("alice"))).thenReturn(vip);

        Map<String, Object> resp = c.grant("Bearer admin-token", null,
                Map.of("userId", "uid-user", "planType", "vip1", "operator", "spoofed-admin"));
        assertEquals(0, resp.get("code"));
        verify(commerce).grant("uid-user", "vip1", null, "alice");
        verify(commerce, never()).grant(any(), any(), any(), eq("spoofed-admin"));
    }

    @Test
    void grantViaInternalTokenAuditsInternalOperator() {
        CommerceService commerce = mock(CommerceService.class);
        AdminGuard guard = mock(AdminGuard.class);
        CommerceController c = new CommerceController(commerce, guard);
        when(guard.requireAdmin(null, "internal-secret"))
                .thenReturn(new AdminGuard.Principal(AdminGuard.INTERNAL_OPERATOR, null, "ADMIN", true));
        when(commerce.grant(eq("uid-user"), eq("vip2"), isNull(), eq(AdminGuard.INTERNAL_OPERATOR)))
                .thenReturn(new UserVip());
        Map<String, Object> resp = c.grant(null, "internal-secret",
                Map.of("userId", "uid-user", "planType", "vip2", "operator", "admin-ui"));
        assertEquals(0, resp.get("code"));
        verify(commerce).grant("uid-user", "vip2", null, AdminGuard.INTERNAL_OPERATOR);
    }

    @Test
    void grantParsesExpireTimeFromMillisNumber() {
        CommerceService commerce = mock(CommerceService.class);
        AdminGuard guard = mock(AdminGuard.class);
        CommerceController c = new CommerceController(commerce, guard);
        when(guard.requireAdmin(null, "tok"))
                .thenReturn(new AdminGuard.Principal("alice", "uid-admin", "ADMIN", false));
        when(commerce.grant(eq("uid-user"), eq("vip1"), eq(new Date(1_900_000_000_000L)), eq("alice")))
                .thenReturn(new UserVip());
        Map<String, Object> resp = c.grant(null, "tok",
                Map.of("userId", "uid-user", "planType", "vip1", "expireTime", 1_900_000_000_000L));
        assertEquals(0, resp.get("code"));
        verify(commerce).grant("uid-user", "vip1", new Date(1_900_000_000_000L), "alice");
    }

    @Test
    void grantParsesJacksonIso8601ExpireTimeString() {
        CommerceService commerce = mock(CommerceService.class);
        AdminGuard guard = mock(AdminGuard.class);
        CommerceController c = new CommerceController(commerce, guard);
        when(guard.requireAdmin(null, "tok"))
                .thenReturn(new AdminGuard.Principal("alice", "uid-admin", "ADMIN", false));
        String iso = "2030-01-02T03:04:05Z";
        Date expected = Date.from(Instant.parse(iso));
        when(commerce.grant(eq("uid-user"), eq("vip2"), eq(expected), eq("alice")))
                .thenReturn(new UserVip());
        Map<String, Object> resp = c.grant(null, "tok",
                Map.of("userId", "uid-user", "planType", "vip2", "expireTime", iso));
        assertEquals(0, resp.get("code"));
        verify(commerce).grant("uid-user", "vip2", expected, "alice");
    }

    @Test
    void parseExpireTimeRejectsInvalidString() {
        assertThrows(RuntimeException.class, () -> CommerceController.parseExpireTime("not-a-time"));
        assertNull(CommerceController.parseExpireTime(null));
    }

    @Test
    void userBindEndpointsUseCurrentUserIdArgument() {
        CommerceService commerce = mock(CommerceService.class);
        AdminGuard guard = mock(AdminGuard.class);
        CommerceController c = new CommerceController(commerce, guard);
        c.bindEmail("uid-1", Map.of("email", "a@b.com"));
        c.bindPhone("uid-1", Map.of("phone", "13800138000"));
        c.bindWebhooks("uid-1", Map.of("dingtalk", "https://example.com/hook", "channelDefault", "dd"));
        verify(commerce).bindEmail("uid-1", "a@b.com");
        verify(commerce).bindPhone("uid-1", "13800138000");
        verify(commerce).bindWebhooks("uid-1", "https://example.com/hook", null, "dd");
    }

    @Test
    void planPreservesAllUserVipFieldsAndMasksWebhooks() {
        CommerceService commerce = mock(CommerceService.class);
        AdminGuard guard = mock(AdminGuard.class);
        CommerceController c = new CommerceController(commerce, guard);
        UserVip vip = new UserVip();
        vip.setUserId("uid-1");
        vip.setPlanType("vip2");
        vip.setH5MaxSub(20);
        vip.setApiMaxSub(100);
        vip.setAllowSms(true);
        vip.setChannelDefault("feishu");
        Date expire = new Date(1_900_000_000_000L);
        vip.setExpireTime(expire);
        when(commerce.planOf("uid-1")).thenReturn(vip);
        when(commerce.maskedWebhookBindings("uid-1")).thenReturn(
                Map.of("dingtalkWebhook", "https://oapi.dingtalk.com/robot?access_token=***|***",
                        "feishuWebhook", "https://open.feishu.cn/hook/a|***"));
        Map<String, Object> resp = c.plan("uid-1");
        assertEquals(0, resp.get("code"));
        @SuppressWarnings("unchecked")
        Map<String, Object> data = (Map<String, Object>) resp.get("data");
        assertEquals("uid-1", data.get("userId"));
        assertEquals("vip2", data.get("planType"));
        assertEquals(20, data.get("h5MaxSub"));
        assertEquals(100, data.get("apiMaxSub"));
        assertEquals(true, data.get("allowSms"));
        assertEquals("feishu", data.get("channelDefault"));
        assertEquals(expire, data.get("expireTime"));
        assertFalse(String.valueOf(data.get("dingtalkWebhook")).contains("real-secret"));
        assertFalse(String.valueOf(data.get("feishuWebhook")).contains("real-secret"));
    }
}
