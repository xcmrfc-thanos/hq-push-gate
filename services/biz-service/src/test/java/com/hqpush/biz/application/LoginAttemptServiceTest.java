package com.hqpush.biz.application;

import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentMatchers;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;
import org.springframework.data.redis.core.script.RedisScript;

import java.time.Duration;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** 账号锁定：窗口内失败计数（原子 Lua）、阈值触发锁定、成功清除。 */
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
    @SuppressWarnings("unchecked")
    void failuresBelowThresholdDoNotLock() {
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(1L, 2L, 3L);
        svc.recordFailure("alice");
        verify(ops, never()).set(eq("auth:lock:alice"), anyString(), any(Duration.class));
        svc.recordFailure("alice");
        svc.recordFailure("alice");
        verify(ops, never()).set(eq("auth:lock:alice"), anyString(), any(Duration.class));
        verify(redis, times(3)).execute(ArgumentMatchers.<RedisScript<Long>>any(),
                eq(java.util.List.of("auth:fail:alice")), eq("900"));
    }

    @Test
    @SuppressWarnings("unchecked")
    void fifthFailureLocksAccountAndClearsCounter() {
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(5L);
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
    @SuppressWarnings("unchecked")
    void redisFailureDoesNotBreakLogin() {
        when(redis.hasKey(anyString())).thenThrow(new RuntimeException("redis down"));
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any()))
                .thenThrow(new RuntimeException("redis down"));
        assertDoesNotThrow(() -> svc.checkLocked("alice"));
        assertDoesNotThrow(() -> svc.recordFailure("alice"));
        assertDoesNotThrow(() -> svc.clear("alice"));
    }
}
