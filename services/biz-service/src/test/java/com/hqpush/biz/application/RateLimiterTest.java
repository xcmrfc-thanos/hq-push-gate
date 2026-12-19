package com.hqpush.biz.application;

import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;

import java.time.Duration;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.ArgumentMatchers.eq;
import static org.mockito.Mockito.*;

/** 按账号/手机号 Redis 限流：首请求设 TTL、超限抛 429 带 Retry-After、Redis 故障放行。 */
class RateLimiterTest {

    private StringRedisTemplate redis;
    private ValueOperations<String, String> ops;
    private RateLimiter limiter;

    @BeforeEach
    @SuppressWarnings("unchecked")
    void setup() {
        redis = Mockito.mock(StringRedisTemplate.class);
        ops = Mockito.mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(ops);
        limiter = new RateLimiter(redis, 3, 5, 2);
    }

    @Test
    void firstRequestSetsExpireAndWithinLimitPasses() {
        when(ops.increment(anyString())).thenReturn(1L);
        limiter.checkAuthAccount("Alice");
        verify(redis).expire(startsWith("rl:auth:acct:alice:"), eq(Duration.ofSeconds(60)));
    }

    @Test
    void exceedingAuthAccountLimitThrowsWithRetryAfter() {
        when(ops.increment(startsWith("rl:auth:acct:bob:"))).thenReturn(4L);
        var ex = assertThrows(RateLimiter.RateLimitExceededException.class,
                () -> limiter.checkAuthAccount("bob"));
        assertTrue(ex.retryAfterSeconds() >= 1 && ex.retryAfterSeconds() <= 60);
    }

    @Test
    void phoneLimitUsesHourWindow() {
        when(ops.increment(startsWith("rl:phone:13800138000:"))).thenReturn(3L);
        var ex = assertThrows(RateLimiter.RateLimitExceededException.class,
                () -> limiter.checkPhone("13800138000"));
        assertTrue(ex.retryAfterSeconds() >= 1 && ex.retryAfterSeconds() <= 3600);
    }

    @Test
    void accountActionLimitApplies() {
        when(ops.increment(startsWith("rl:acct:action:uid-1:"))).thenReturn(6L);
        assertThrows(RateLimiter.RateLimitExceededException.class, () -> limiter.checkAccountAction("uid-1"));
    }

    @Test
    void redisFailureAllowsRequest() {
        when(ops.increment(anyString())).thenThrow(new RuntimeException("redis down"));
        assertDoesNotThrow(() -> limiter.checkAuthAccount("alice"));
    }
}
