package com.hqpush.biz.application;

import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.script.DefaultRedisScript;

import java.util.List;

/** Redis 固定窗口原子计数 Lua：INCR + 首次/TTL 丢失时 EXPIRE（docs/11 §3.3 / 契约修复）。 */
final class RedisAtomicCounter {

    private RedisAtomicCounter() {
    }

    private static final DefaultRedisScript<Long> INCR_WITH_TTL = new DefaultRedisScript<>(
            "local n = redis.call('INCR', KEYS[1])\n"
                    + "if n == 1 or redis.call('TTL', KEYS[1]) < 0 then\n"
                    + "  redis.call('EXPIRE', KEYS[1], tonumber(ARGV[1]))\n"
                    + "end\n"
                    + "return n",
            Long.class);

    static Long incrWithTtl(StringRedisTemplate redis, String key, long ttlSeconds) {
        return redis.execute(INCR_WITH_TTL, List.of(key), String.valueOf(ttlSeconds));
    }
}
