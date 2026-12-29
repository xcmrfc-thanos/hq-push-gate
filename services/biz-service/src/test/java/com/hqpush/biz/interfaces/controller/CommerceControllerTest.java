package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.CommerceService;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.interfaces.dto.AdminDtos;
import com.hqpush.biz.interfaces.dto.CommerceDtos;
import org.junit.jupiter.api.Test;

import java.time.Instant;
import java.util.Date;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** CommerceController 单测：套餐发放、到期时间解析与用户面 PlanResponse（无废弃 webhook 绑定）。 */
class CommerceControllerTest {

    @Test
    void grantUsesAuthenticatedAdminOperatorAndParsesExpireTime() {
        CommerceService commerce = mock(CommerceService.class);
        AdminGuard guard = mock(AdminGuard.class);
        when(guard.requireAdmin("Bearer tok", null))
                .thenReturn(new AdminGuard.Principal("admin-alice", "uid-admin", "ADMIN", false));
        UserVip granted = new UserVip();
        granted.setUserId("u1");
        granted.setPlanType("vip2");
        when(commerce.grant(eq("u1"), eq("vip2"), any(Date.class), eq("admin-alice"))).thenReturn(granted);

        CommerceController c = new CommerceController(commerce, guard);
        Map<String, Object> resp = c.grant("Bearer tok", null,
                new AdminDtos.GrantPlanRequest("u1", "vip2", "2027-01-01T00:00:00Z"));
        assertEquals(0, resp.get("code"));
        assertEquals(Date.from(Instant.parse("2027-01-01T00:00:00Z")),
                CommerceController.parseExpireTime("2027-01-01T00:00:00Z"));
        assertThrows(BadRequestException.class, () -> CommerceController.parseExpireTime("not-a-date"));
    }

    @Test
    void planAndBindingsReturnCleanPlanResponse() {
        CommerceService commerce = mock(CommerceService.class);
        UserVip vip = new UserVip();
        vip.setUserId("u1");
        vip.setPlanType("vip1");
        vip.setH5MaxSub(10);
        vip.setApiMaxSub(50);
        vip.setAllowSms(true);
        vip.setChannelDefault("email");
        when(commerce.planOf("u1")).thenReturn(vip);

        CommerceController c = new CommerceController(commerce, mock(AdminGuard.class));
        c.bindEmail("u1", new CommerceDtos.BindEmailRequest("a@example.com"));
        c.bindPhone("u1", new CommerceDtos.BindPhoneRequest("13800138000"));
        verify(commerce).bindEmail("u1", "a@example.com");
        verify(commerce).bindPhone("u1", "13800138000");

        Map<String, Object> planResp = c.plan("u1");
        CommerceDtos.PlanResponse data = (CommerceDtos.PlanResponse) planResp.get("data");
        assertEquals("vip1", data.planType());
        assertTrue(data.allowSms());
    }
}
