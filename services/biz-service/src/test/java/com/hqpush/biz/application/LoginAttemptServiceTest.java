package com.hqpush.biz.application;

import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;

import java.time.Duration;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.ArgumentMatchers.eq;
import static org.mockito.Mockito.*;

/** 账号锁定：窗口内失败计数、阈值触发锁定、成功清除。 */
class LoginAttemptServiceTest {

    private StringRedisTemplate redis;
    private ValueOperations<String, String> ops;
    private LoginAttemptService svc;

    @BeforeEach
    @SuppressWarnings("unchecked")
    void setup() {
        redis = Mockito.mock(StringRedisTemplate.class);
        ops = Mockito.mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(ops);
        svc = new LoginAttemptService(redis, 5, 900, 600);
    }

    @Test
    void failuresBelowThresholdDoNotLock() {
        when(ops.increment("auth:fail:alice")).thenReturn(1L, 2L, 3L);
        svc.recordFailure("alice");
        verify(redis).expire(eq("auth:fail:alice"), eq(Duration.ofSeconds(900)));
        verify(ops, never()).set(eq("auth:lock:alice"), anyString(), any(Duration.class));
        svc.recordFailure("alice");
        svc.recordFailure("alice");
        verify(ops, never()).set(eq("auth:lock:alice"), anyString(), any(Duration.class));
    }

    @Test
    void fifthFailureLocksAccountAndClearsCounter() {
        when(ops.increment("auth:fail:bob")).thenReturn(5L);
        svc.recordFailure("bob");
        verify(ops).set("auth:lock:bob", "1", Duration.ofSeconds(600));
        verify(redis).delete("auth:fail:bob");
    }

    @Test
    void lockedAccountRejectsWithRetryAfterFromTtl() {
        when(redis.hasKey("auth:lock:alice")).thenReturn(true);
        when(redis.getExpire("auth:lock:alice", TimeUnit.SECONDS)).thenReturn(321L);
        var ex = assertThrows(LoginAttemptService.AccountLockedException.class, () -> svc.checkLocked("ALICE"));
        assertEquals(321L, ex.retryAfterSeconds());
    }

    @Test
    void checkLockedFallsBackToConfiguredLockSecondsWhenTtlUnavailable() {
        when(redis.hasKey("auth:lock:alice")).thenReturn(true);
        when(redis.getExpire("auth:lock:alice", TimeUnit.SECONDS)).thenReturn(-1L);
        var ex = assertThrows(LoginAttemptService.AccountLockedException.class, () -> svc.checkLocked("alice"));
        assertEquals(600L, ex.retryAfterSeconds());
    }

    @Test
    void clearRemovesCounterAndLock() {
        svc.clear("alice");
        verify(redis).delete("auth:fail:alice");
        verify(redis).delete("auth:lock:alice");
    }

    @Test
    void redisFailureDoesNotBreakLogin() {
        when(redis.hasKey(anyString())).thenThrow(new RuntimeException("redis down"));
        assertDoesNotThrow(() -> svc.checkLocked("alice"));
        assertDoesNotThrow(() -> svc.recordFailure("alice"));
        assertDoesNotThrow(() -> svc.clear("alice"));
    }
}
