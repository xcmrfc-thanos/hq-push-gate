package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.RateLimitExceededException;
import com.hqpush.biz.infrastructure.redis.RedisAtomicCounter;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Service;

import java.time.Duration;
import java.util.Locale;
import java.util.concurrent.TimeUnit;

/**
 * 登录失败锁定服务：基于 Redis 滑动计数统计连续失败次数，达阈值后写入定时锁定标记。
 */
@Service
public class LoginAttemptService {

    static final String PREFIX_FAIL = "auth:fail:";
    static final String PREFIX_LOCK = "auth:lock:";

    private final StringRedisTemplate redis;
    private final int maxFailures;
    private final Duration failureWindow;
    private final Duration lockDuration;

    public LoginAttemptService(StringRedisTemplate redis,
                               @Value("${hq.auth.lockout.max-failures:5}") int maxFailures,
                               @Value("${hq.auth.lockout.window-seconds:900}") long windowSeconds,
                               @Value("${hq.auth.lockout.lock-seconds:900}") long lockSeconds) {
        this.redis = redis;
        this.maxFailures = Math.max(1, maxFailures);
        this.failureWindow = Duration.ofSeconds(Math.max(1, windowSeconds));
        this.lockDuration = Duration.ofSeconds(Math.max(1, lockSeconds));
    }

    /** 校验账号是否处于锁定期；锁定则抛出带剩余退避秒数的 {@link RateLimitExceededException}。 */
    public void checkLocked(String username) {
        String key = lockKey(username);
        Boolean locked;
        try {
            locked = redis.hasKey(key);
        } catch (Exception e) {
            return;
        }
        if (!Boolean.TRUE.equals(locked)) {
            return;
        }
        long retryAfter = lockDuration.getSeconds();
        try {
            Long ttl = redis.getExpire(key, TimeUnit.SECONDS);
            if (ttl != null && ttl > 0) {
                retryAfter = ttl;
            }
        } catch (Exception ignored) {
            // 保留默认锁定时长
        }
        throw new RateLimitExceededException("account locked due to repeated failed logins", retryAfter);
    }

    /** 记录一次登录失败；达到阈值后写入锁定标记并清理失败计数。 */
    public void recordFailure(String username) {
        String key = failKey(username);
        try {
            Long n = RedisAtomicCounter.incrWithTtl(redis, key, failureWindow.getSeconds());
            if (n != null && n >= maxFailures) {
                redis.opsForValue().set(lockKey(username), "1", lockDuration);
                redis.delete(key);
            }
        } catch (Exception ignored) {
            // Redis 故障时可用性优先
        }
    }

    /** 登录成功后清理失败计数与锁定标记。 */
    public void clear(String username) {
        try {
            redis.delete(failKey(username));
            redis.delete(lockKey(username));
        } catch (Exception ignored) {
            // best-effort
        }
    }

    public int maxFailures() {
        return maxFailures;
    }

    private static String failKey(String username) {
        return PREFIX_FAIL + normalize(username);
    }

    private static String lockKey(String username) {
        return PREFIX_LOCK + normalize(username);
    }

    private static String normalize(String username) {
        return username == null ? "" : username.trim().toLowerCase(Locale.ROOT);
    }
}
