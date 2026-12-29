package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.infrastructure.persistence.AuditMapper;
import com.hqpush.biz.infrastructure.persistence.UserMapper;
import com.hqpush.biz.infrastructure.persistence.UserVipMapper;
import com.hqpush.biz.infrastructure.redis.RateLimiter;
import com.hqpush.biz.infrastructure.redis.VipCache;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.support.SimpleTransactionStatus;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;

import java.util.Date;
import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** CommerceService 单测：原生 BOOLEAN、FOR UPDATE 复核防续期覆盖、VipCache 提交后刷新与邮箱/手机绑定。 */
class CommerceServiceTest {

    @Test
    void bindEmailAndPhoneValidateFormatAndRateLimit() {
        UserMapper users = Mockito.mock(UserMapper.class);
        RateLimiter rl = Mockito.mock(RateLimiter.class);
        CommerceService svc = new CommerceService(
                Mockito.mock(UserVipMapper.class), users, Mockito.mock(AuditMapper.class),
                Mockito.mock(VipCache.class), rl, null);

        svc.bindEmail("uid-1", "alice@example.com");
        svc.bindPhone("uid-1", "13800138000");
        verify(rl, times(2)).checkAccountAction("uid-1");
        verify(rl).checkPhone("13800138000");
        verify(users).updateEmail("uid-1", "alice@example.com");
        verify(users).updatePhone("uid-1", "13800138000");

        assertThrows(BadRequestException.class, () -> svc.bindPhone("uid-1", "123"));
        assertThrows(BadRequestException.class, () -> svc.bindEmail("uid-1", "not-an-email"));
    }

    @Test
    void planOfUsesFullCacheAndPreservesChannelOnBackfill() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        Date future = new Date(System.currentTimeMillis() + 86_400_000L);
        when(cache.get("uid-1")).thenReturn(new VipCache.CachedVip("vip3", "dd", future));
        CommerceService svc = new CommerceService(
                vip, Mockito.mock(UserMapper.class), Mockito.mock(AuditMapper.class),
                cache, Mockito.mock(RateLimiter.class), null);

        UserVip hit = svc.planOf("uid-1");
        assertEquals("vip3", hit.getPlanType());
        assertEquals("dd", hit.getChannelDefault());
        assertTrue(hit.isAllowSms());
        verifyNoInteractions(vip);

        when(cache.get("uid-2")).thenReturn(null);
        UserVip stored = new UserVip();
        stored.setUserId("uid-2");
        stored.setPlanType("vip2");
        stored.setChannelDefault("feishu");
        stored.setExpireTime(future);
        stored.setAllowSms(true);
        when(vip.findByUserId("uid-2")).thenReturn(stored);
        UserVip backfilled = svc.planOf("uid-2");
        assertEquals("feishu", backfilled.getChannelDefault());
        verify(cache).set("uid-2", "vip2", future, "feishu");
    }

    @Test
    void grantRefreshesCacheOnlyAfterTransactionCommit() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        AuditMapper audit = Mockito.mock(AuditMapper.class);
        UserVip existing = new UserVip();
        existing.setChannelDefault("feishu");
        when(vip.findByUserId("uid-2")).thenReturn(existing);
        CommerceService svc = new CommerceService(
                vip, Mockito.mock(UserMapper.class), audit, cache, Mockito.mock(RateLimiter.class), null);
        Date expire = new Date(System.currentTimeMillis() + 86_400_000L);

        TransactionSynchronizationManager.initSynchronization();
        try {
            svc.grant("uid-2", "vip1", expire, "admin");
            verify(cache, never()).set(anyString(), anyString(), any(), anyString());
            List<TransactionSynchronization> syncs = TransactionSynchronizationManager.getSynchronizations();
            syncs.get(0).afterCommit();
            verify(cache).set("uid-2", "vip1", expire, "feishu");
        } finally {
            TransactionSynchronizationManager.clearSynchronization();
        }
    }

    @Test
    void expireOverdueLocksRowAndRechecksExpireTimeToSkipConcurrentRenewal() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        AuditMapper audit = Mockito.mock(AuditMapper.class);
        PlatformTransactionManager tx = Mockito.mock(PlatformTransactionManager.class);
        when(tx.getTransaction(any())).thenAnswer(inv -> new SimpleTransactionStatus());
        when(vip.findExpired(any(Date.class))).thenReturn(List.of("u-expired", "u-renewed"));

        UserVip expiredRow = new UserVip();
        expiredRow.setUserId("u-expired");
        expiredRow.setPlanType("vip1");
        expiredRow.setChannelDefault("feishu");
        expiredRow.setExpireTime(new Date(System.currentTimeMillis() - 60_000L));
        when(vip.findByUserIdForUpdate("u-expired")).thenReturn(expiredRow);

        UserVip renewedRow = new UserVip();
        renewedRow.setUserId("u-renewed");
        renewedRow.setPlanType("vip2");
        renewedRow.setChannelDefault("dd");
        renewedRow.setExpireTime(new Date(System.currentTimeMillis() + 86_400_000L));
        when(vip.findByUserIdForUpdate("u-renewed")).thenReturn(renewedRow);

        CommerceService svc = new CommerceService(
                vip, Mockito.mock(UserMapper.class), audit, cache, Mockito.mock(RateLimiter.class), tx);

        assertEquals(1, svc.expireOverdue());
        verify(vip).findByUserIdForUpdate("u-expired");
        verify(vip).findByUserIdForUpdate("u-renewed");
        verify(vip, times(1)).upsert(argThat(v -> "u-expired".equals(v.getUserId())
                && "free".equals(v.getPlanType()) && !v.isAllowSms() && "feishu".equals(v.getChannelDefault())));
        verify(cache).set("u-expired", "free", null, "feishu");
        verify(cache, never()).set(eq("u-renewed"), anyString(), any(), anyString());
        verify(audit, times(1)).insert(eq("scheduler"), eq("expire_downgrade"), eq("user"), eq("u-expired"), anyString());
    }

    @Test
    void expireOverdueLoopsFullBatchesUntilUnder200() {
        UserVipMapper vip = Mockito.mock(UserVipMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        AuditMapper audit = Mockito.mock(AuditMapper.class);
        List<String> fullBatch = java.util.stream.IntStream.range(0, 200).mapToObj(i -> "u-" + i).toList();
        List<String> tailBatch = List.of("u-200", "u-201");
        when(vip.findExpired(any(Date.class))).thenReturn(fullBatch).thenReturn(tailBatch);
        when(vip.findByUserIdForUpdate(anyString())).thenAnswer(inv -> {
            UserVip row = new UserVip();
            row.setUserId(inv.getArgument(0));
            row.setPlanType("vip1");
            row.setChannelDefault("email");
            row.setExpireTime(new Date(System.currentTimeMillis() - 60_000L));
            return row;
        });

        CommerceService svc = new CommerceService(
                vip, Mockito.mock(UserMapper.class), audit, cache, Mockito.mock(RateLimiter.class), null);
        assertEquals(202, svc.expireOverdue());
        verify(vip, times(2)).findExpired(any(Date.class));
        verify(vip, times(202)).upsert(any(UserVip.class));
    }
}
