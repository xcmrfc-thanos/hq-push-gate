package com.hqpush.biz.application;

import org.springframework.beans.factory.annotation.Value;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Service;

import java.time.Duration;
import java.util.Locale;

/**
 * 登录失败锁定（docs/13 §四 认证与权限缺口）：
 * Redis 计数器 {@code auth:fail:{username}} 统计窗口内失败次数，达到阈值后写
 * {@code auth:lock:{username}}（TTL=lock-seconds）；成功登录清除计数与锁定。
 * 多实例共享状态；Redis 故障时记录告警并放行（可用性优先，JWT 校验本身不依赖本服务）。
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

    /** 校验当前账号是否处于锁定期；锁定则抛 AccountLockedException（带剩余秒数）。 */
    public void checkLocked(String username) {
        String key = lockKey(username);
        Boolean locked;
        try {
            locked = redis.hasKey(key);
        } catch (Exception e) {
            return; // Redis 不可用时放行（避免整站无法登录），由监控告警兜底
        }
        if (!Boolean.TRUE.equals(locked)) {
            return;
        }
        long retryAfter = lockDuration.getSeconds();
        try {
            Long ttl = redis.getExpire(key, java.util.concurrent.TimeUnit.SECONDS);
            if (ttl != null && ttl > 0) {
                retryAfter = ttl;
            }
        } catch (Exception ignored) {
            // 保留默认锁定时长
        }
        throw new AccountLockedException(retryAfter);
    }

    /** 记录一次失败；达到阈值后写入锁定标记并清空失败计数。 */
    public void recordFailure(String username) {
        String key = failKey(username);
        try {
            Long n = redis.opsForValue().increment(key);
            if (n != null && n == 1L) {
                redis.expire(key, failureWindow);
            }
            if (n != null && n >= maxFailures) {
                redis.opsForValue().set(lockKey(username), "1", lockDuration);
                redis.delete(key);
            }
        } catch (Exception ignored) {
            // Redis 不可用时放行（可用性优先）
        }
    }

    /** 登录成功后清除失败计数与锁定标记。 */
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

    public static class AccountLockedException extends RuntimeException {
        private final long retryAfterSeconds;

        public AccountLockedException(long retryAfterSeconds) {
            super("account locked due to repeated failed logins");
            this.retryAfterSeconds = Math.max(1, retryAfterSeconds);
        }

        public long retryAfterSeconds() {
            return retryAfterSeconds;
        }
    }
}
