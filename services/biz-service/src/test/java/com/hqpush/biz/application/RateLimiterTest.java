package com.hqpush.biz.application;

import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentMatchers;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.script.RedisScript;

import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyList;
import static org.mockito.ArgumentMatchers.argThat;
import static org.mockito.ArgumentMatchers.eq;
import static org.mockito.Mockito.*;

/** 按账号/手机号 Redis 原子限流：超限抛 429 带 Retry-After、Redis 故障放行。 */
class RateLimiterTest {

    private StringRedisTemplate redis;
    private RateLimiter limiter;

    @BeforeEach
    @SuppressWarnings("unchecked")
    void setup() {
        redis = Mockito.mock(StringRedisTemplate.class);
        limiter = new RateLimiter(redis, 3, 5, 2);
    }

    @Test
    @SuppressWarnings("unchecked")
    void firstRequestWithinLimitPassesAndUsesAtomicScript() {
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(1L);
        limiter.checkAuthAccount("Alice");
        verify(redis).execute(ArgumentMatchers.<RedisScript<Long>>any(),
                argThat(keys -> keys instanceof List<?> l && l.size() == 1
                        && String.valueOf(l.get(0)).startsWith("rl:auth:acct:alice:")),
                eq("60"));
    }

    @Test
    @SuppressWarnings("unchecked")
    void exceedingAuthAccountLimitThrowsWithRetryAfter() {
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(4L);
        var ex = assertThrows(RateLimiter.RateLimitExceededException.class,
                () -> limiter.checkAuthAccount("bob"));
        assertTrue(ex.retryAfterSeconds() >= 1 && ex.retryAfterSeconds() <= 60);
    }

    @Test
    @SuppressWarnings("unchecked")
    void phoneLimitUsesHourWindow() {
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(3L);
        var ex = assertThrows(RateLimiter.RateLimitExceededException.class,
                () -> limiter.checkPhone("13800138000"));
        assertTrue(ex.retryAfterSeconds() >= 1 && ex.retryAfterSeconds() <= 3600);
        verify(redis).execute(ArgumentMatchers.<RedisScript<Long>>any(),
                argThat(keys -> keys instanceof List<?> l && l.size() == 1
                        && String.valueOf(l.get(0)).startsWith("rl:phone:13800138000:")),
                eq("3600"));
    }

    @Test
    @SuppressWarnings("unchecked")
    void accountActionLimitApplies() {
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(6L);
        assertThrows(RateLimiter.RateLimitExceededException.class, () -> limiter.checkAccountAction("uid-1"));
    }

    @Test
    @SuppressWarnings("unchecked")
    void redisFailureAllowsRequest() {
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any()))
                .thenThrow(new RuntimeException("redis down"));
        assertDoesNotThrow(() -> limiter.checkAuthAccount("alice"));
    }
}
