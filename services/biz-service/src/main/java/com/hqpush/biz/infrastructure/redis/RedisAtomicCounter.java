package com.hqpush.biz.infrastructure.redis;

import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.script.DefaultRedisScript;

import java.util.List;

/**
 * Redis 固定窗口原子计数工具（Lua {@code INCR} + 首次或无过期时间时 {@code EXPIRE}）。
 */
public final class RedisAtomicCounter {

    private static final DefaultRedisScript<Long> INCR_WITH_TTL = new DefaultRedisScript<>(
            "local n = redis.call('INCR', KEYS[1])\n"
                    + "if n == 1 or redis.call('TTL', KEYS[1]) < 0 then\n"
                    + "  redis.call('EXPIRE', KEYS[1], tonumber(ARGV[1]))\n"
                    + "end\n"
                    + "return n",
            Long.class);

    private RedisAtomicCounter() {
    }

    public static Long incrWithTtl(StringRedisTemplate redis, String key, long ttlSeconds) {
        return redis.execute(INCR_WITH_TTL, List.of(key), String.valueOf(ttlSeconds));
    }
}
