package com.hqpush.biz.infrastructure.redis;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.script.DefaultRedisScript;
import org.springframework.stereotype.Component;

import java.time.Duration;
import java.util.List;
import java.util.Optional;
import java.util.UUID;
import java.util.function.Supplier;

/**
 * 分布式任务互斥锁模板（Template Method 模式，基于 Redis {@code SET NX PX} + Lua 原子校验释放）。
 *
 * <p>由 {@code RadarScheduler}、{@code CommerceScheduler} 与 {@code RetentionScheduler} 统一复用，
 * 避免多副本定时任务重复执行及手写锁生命周期样板代码。</p>
 */
@Component
public class DistributedLockTemplate {

    private static final Logger log = LoggerFactory.getLogger(DistributedLockTemplate.class);

    private static final DefaultRedisScript<Long> RELEASE = new DefaultRedisScript<>(
            "if redis.call('get', KEYS[1]) == ARGV[1] then return redis.call('del', KEYS[1]) else return 0 end",
            Long.class);

    private final StringRedisTemplate redis;
    private final String owner = UUID.randomUUID().toString();

    public DistributedLockTemplate(StringRedisTemplate redis) {
        this.redis = redis;
    }

    /** 尝试获取指定键的互斥锁。 */
    public boolean tryAcquire(String key, Duration ttl) {
        return Boolean.TRUE.equals(redis.opsForValue().setIfAbsent(key, owner, ttl));
    }

    /** 原子校验持有者后释放锁；释放失败仅依赖 TTL 兜底，不掩盖业务异常。 */
    public void release(String key) {
        try {
            redis.execute(RELEASE, List.of(key), owner);
        } catch (Exception ignored) {
            // 释放异常依赖 TTL 过期兜底
        }
    }

    /** 模板方法：抢锁成功则执行 {@code action} 并确保退出前释放锁；未抢到锁直接返回 {@code false}。 */
    public boolean executeWithLock(String lockKey, Duration ttl, Runnable action) {
        if (!tryAcquire(lockKey, ttl)) {
            return false;
        }
        try {
            action.run();
            return true;
        } finally {
            release(lockKey);
        }
    }

    /** 模板方法：抢锁成功则执行 {@code action} 并返回结果；未抢到锁返回 {@link Optional#empty()}。 */
    public <T> Optional<T> executeWithLock(String lockKey, Duration ttl, Supplier<T> action) {
        if (!tryAcquire(lockKey, ttl)) {
            return Optional.empty();
        }
        try {
            return Optional.ofNullable(action.get());
        } finally {
            release(lockKey);
        }
    }

    /** 模板方法（容错调度变体）：抢锁或执行异常时记录错误日志而不向外抛中断调度线程。 */
    public void executeScheduled(String lockKey, Duration ttl, String taskName, Runnable action) {
        try {
            executeWithLock(lockKey, ttl, action);
        } catch (Exception e) {
            log.error("scheduled task {} failed", taskName, e);
        }
    }
}
