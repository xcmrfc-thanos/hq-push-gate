package com.hqpush.biz.application;

import com.hqpush.biz.domain.AuditMapper;
import com.hqpush.biz.domain.UserMapper;
import com.hqpush.biz.domain.UserVipMapper;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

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
}
