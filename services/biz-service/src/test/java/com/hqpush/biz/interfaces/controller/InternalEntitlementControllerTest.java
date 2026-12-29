package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.exception.UnauthorizedException;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.infrastructure.persistence.UserVipMapper;
import com.hqpush.biz.infrastructure.security.InternalTokenService;
import org.junit.jupiter.api.Test;

import java.util.Date;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/** InternalEntitlementController 内部权益回源单测。 */
class InternalEntitlementControllerTest {

    @Test
    @SuppressWarnings("unchecked")
    void validatesInternalTokenAndReturnsEntitlement() {
        InternalTokenService tokens = new InternalTokenService("cur-tok", "prev-tok", "dev");
        UserVipMapper vips = mock(UserVipMapper.class);
        UserVip vip = new UserVip();
        vip.setPlanType("vip2");
        vip.setExpireTime(new Date(1_800_000_000_000L));
        when(vips.findByUserId("uid-1")).thenReturn(vip);

        InternalEntitlementController c = new InternalEntitlementController(tokens, vips);
        UnauthorizedException ex = assertThrows(UnauthorizedException.class, () -> c.entitlement("bad", "uid-1"));
        assertEquals(40103, ex.code());

        Map<String, Object> data = (Map<String, Object>) c.entitlement("prev-tok", "uid-1").get("data");
        assertEquals("vip2", data.get("plan_type"));
        assertEquals(1_800_000_000_000L, data.get("expire_time"));
    }
}
