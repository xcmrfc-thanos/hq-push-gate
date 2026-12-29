package com.hqpush.biz.infrastructure.redis;

import com.hqpush.biz.application.exception.RateLimitExceededException;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentMatchers;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.script.RedisScript;

import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** 固定窗口原子限流单测。 */
class RateLimiterTest {

    private StringRedisTemplate redis;
    private RateLimiter limiter;

    @BeforeEach
    void setup() {
        redis = Mockito.mock(StringRedisTemplate.class);
        limiter = new RateLimiter(redis, 3, 5, 2);
    }

    @Test
    @SuppressWarnings("unchecked")
    void allowsWithinLimitAndBlocksWhenExceeded() {
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(1L);
        limiter.checkAuthAccount("Alice");
        verify(redis).execute(ArgumentMatchers.<RedisScript<Long>>any(),
                argThat(keys -> keys instanceof List<?> l && l.size() == 1
                        && String.valueOf(l.get(0)).startsWith("rl:auth:acct:alice:")),
                eq("60"));

        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(4L);
        RateLimitExceededException ex = assertThrows(RateLimitExceededException.class,
                () -> limiter.checkAuthAccount("bob"));
        assertTrue(ex.retryAfterSeconds() >= 1 && ex.retryAfterSeconds() <= 60);
    }

    @Test
    @SuppressWarnings("unchecked")
    void phoneAndAccountActionLimitsAndRedisFailureBypass() {
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(3L);
        assertThrows(RateLimitExceededException.class, () -> limiter.checkPhone("13800138000"));

        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(6L);
        assertThrows(RateLimitExceededException.class, () -> limiter.checkAccountAction("uid-1"));

        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any()))
                .thenThrow(new RuntimeException("redis down"));
        assertDoesNotThrow(() -> limiter.checkAuthAccount("alice"));
    }
}
