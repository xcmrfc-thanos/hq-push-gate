package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.RateLimitExceededException;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentMatchers;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;
import org.springframework.data.redis.core.script.RedisScript;

import java.time.Duration;
import java.util.List;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** LoginAttemptService 登录失败计数与账号锁定单测。 */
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
    void locksOnThresholdAndReturnsRemainingTtl() {
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(5L);
        svc.recordFailure("bob");
        verify(ops).set("auth:lock:bob", "1", Duration.ofSeconds(600));
        verify(redis).delete("auth:fail:bob");

        when(redis.hasKey("auth:lock:alice")).thenReturn(true);
        when(redis.getExpire("auth:lock:alice", TimeUnit.SECONDS)).thenReturn(321L);
        RateLimitExceededException ex = assertThrows(RateLimitExceededException.class, () -> svc.checkLocked("ALICE"));
        assertEquals(321L, ex.retryAfterSeconds());
    }

    @Test
    @SuppressWarnings("unchecked")
    void clearsAndDegradesGracefullyOnRedisError() {
        svc.clear("alice");
        verify(redis).delete("auth:fail:alice");
        verify(redis).delete("auth:lock:alice");

        when(redis.hasKey(anyString())).thenThrow(new RuntimeException("redis down"));
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any()))
                .thenThrow(new RuntimeException("redis down"));
        assertDoesNotThrow(() -> svc.checkLocked("alice"));
        assertDoesNotThrow(() -> svc.recordFailure("alice"));
        verify(redis, atLeastOnce()).execute(ArgumentMatchers.<RedisScript<Long>>any(), eq(List.of("auth:fail:alice")), eq("900"));
    }
}
