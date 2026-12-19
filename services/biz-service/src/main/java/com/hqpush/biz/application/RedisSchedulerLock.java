package com.hqpush.biz.application;

import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.script.DefaultRedisScript;
import org.springframework.stereotype.Component;

import java.time.Duration;
import java.util.List;
import java.util.UUID;

/**
 * 多副本定时任务分布式锁（Redis SET NX PX + Lua compare-and-delete）。
 * biz-service 默认 2 副本；雷达扫描/套餐到期降级必须单副本执行，避免重复触发与重复审计。
 */
@Component
public class RedisSchedulerLock {

    private static final DefaultRedisScript<Long> RELEASE = new DefaultRedisScript<>(
            "if redis.call('get', KEYS[1]) == ARGV[1] then return redis.call('del', KEYS[1]) else return 0 end",
            Long.class);

    private final StringRedisTemplate redis;
    private final String owner = UUID.randomUUID().toString();

    public RedisSchedulerLock(StringRedisTemplate redis) {
        this.redis = redis;
    }

    public boolean tryAcquire(String key, Duration ttl) {
        return Boolean.TRUE.equals(redis.opsForValue().setIfAbsent(key, owner, ttl));
    }

    public void release(String key) {
        try {
            redis.execute(RELEASE, List.of(key), owner);
        } catch (Exception ignored) {
            // 释放失败依赖 TTL 过期；不覆盖任务异常
        }
    }
}
