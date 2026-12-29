package com.hqpush.biz.infrastructure.redis;

import org.junit.jupiter.api.Test;
import org.mockito.ArgumentMatchers;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;
import org.springframework.data.redis.core.script.RedisScript;

import java.time.Duration;
import java.util.List;
import java.util.Optional;
import java.util.concurrent.atomic.AtomicBoolean;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** DistributedLockTemplate 模板方法模式单测。 */
class DistributedLockTemplateTest {

    @Test
    @SuppressWarnings("unchecked")
    void executeWithLockRunsActionAndReleasesEvenOnException() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> ops = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(ops);
        when(ops.setIfAbsent(eq("lock:k1"), anyString(), eq(Duration.ofSeconds(30)))).thenReturn(true);
        DistributedLockTemplate tpl = new DistributedLockTemplate(redis);

        AtomicBoolean ran = new AtomicBoolean(false);
        assertTrue(tpl.executeWithLock("lock:k1", Duration.ofSeconds(30), () -> ran.set(true)));
        assertTrue(ran.get());
        verify(redis).execute(ArgumentMatchers.<RedisScript<Long>>any(), eq(List.of("lock:k1")), anyString());

        assertThrows(IllegalStateException.class, () -> tpl.executeWithLock("lock:k1", Duration.ofSeconds(30), () -> {
            throw new IllegalStateException("boom");
        }));
        verify(redis, times(2)).execute(ArgumentMatchers.<RedisScript<Long>>any(), eq(List.of("lock:k1")), anyString());
    }

    @Test
    @SuppressWarnings("unchecked")
    void executeWithLockSkipsActionWhenLockBusy() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> ops = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(ops);
        when(ops.setIfAbsent(anyString(), anyString(), any(Duration.class))).thenReturn(false);
        DistributedLockTemplate tpl = new DistributedLockTemplate(redis);

        Optional<String> out = tpl.executeWithLock("lock:busy", Duration.ofSeconds(10), () -> "ran");
        assertTrue(out.isEmpty());
        verify(redis, never()).execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any());
    }

    @Test
    @SuppressWarnings("unchecked")
    void executeScheduledSwallowsErrorAfterReleasingLock() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> ops = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(ops);
        when(ops.setIfAbsent(anyString(), anyString(), any(Duration.class))).thenReturn(true);
        DistributedLockTemplate tpl = new DistributedLockTemplate(redis);

        assertDoesNotThrow(() -> tpl.executeScheduled("lock:job", Duration.ofMinutes(1), "job", () -> {
            throw new RuntimeException("transient");
        }));
        verify(redis).execute(ArgumentMatchers.<RedisScript<Long>>any(), eq(List.of("lock:job")), anyString());
    }
}
