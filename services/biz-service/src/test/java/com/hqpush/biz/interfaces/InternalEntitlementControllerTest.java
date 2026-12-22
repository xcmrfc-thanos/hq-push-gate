package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.InternalTokenService;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.UserVipMapper;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

import java.util.Date;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/** 内部权益回源：X-Internal-Token 校验 + 冻结字段 plan_type/expire_time（毫秒）。 */
class InternalEntitlementControllerTest {

    private static final String UID = "01900000-0000-7000-8000-000000000042";
    private UserVipMapper vips;
    private InternalEntitlementController controller;

    @BeforeEach
    void setup() {
        vips = mock(UserVipMapper.class);
        controller = new InternalEntitlementController(
                new InternalTokenService("internal-secret", "old-secret", "dev"), vips);
    }

    @Test
    void returnsFrozenEntitlementShapeForValidInternalToken() {
        UserVip vip = new UserVip();
        vip.setUserId(UID);
        vip.setPlanType("vip1");
        vip.setExpireTime(new Date(1790000000000L));
        when(vips.findByUserId(UID)).thenReturn(vip);

        Map<String, Object> body = controller.entitlement("internal-secret", UID);
        assertEquals(0, body.get("code"));
        assertEquals("ok", body.get("msg"));
        @SuppressWarnings("unchecked")
        Map<String, Object> data = (Map<String, Object>) body.get("data");
        assertEquals("vip1", data.get("plan_type"));
        assertEquals(1790000000000L, data.get("expire_time"));
    }

    @Test
    void acceptsPreviousInternalTokenDuringRotation() {
        when(vips.findByUserId(UID)).thenReturn(null);

        Map<String, Object> body = controller.entitlement("old-secret", UID);
        assertEquals(0, body.get("code"));
        @SuppressWarnings("unchecked")
        Map<String, Object> data = (Map<String, Object>) body.get("data");
        assertEquals("free", data.get("plan_type"));
        assertNull(data.get("expire_time"));
    }

    @Test
    void rejectsMissingOrInvalidInternalToken() {
        AdminGuard.UnauthorizedException missing = assertThrows(AdminGuard.UnauthorizedException.class,
                () -> controller.entitlement(null, UID));
        assertEquals(40103, missing.code());
        AdminGuard.UnauthorizedException wrong = assertThrows(AdminGuard.UnauthorizedException.class,
                () -> controller.entitlement("wrong", UID));
        assertEquals(40103, wrong.code());
        verify(vips, never()).findByUserId(anyString());
    }
}
