package com.hqpush.biz.application;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Component;

import java.time.Duration;
import java.util.Locale;

/**
 * Redis 固定窗口限流（docs/13 §四 防滥用）：
 * - 按账号：登录/注册尝试（rl:auth:acct:{username}:{minuteBucket}）
 * - 按账号动作：绑定/敏感自助操作（rl:acct:action:{uid}:{minuteBucket}）
 * - 按手机号：绑定/短信相关尝试（rl:phone:{phone}:{hourBucket}）
 * Redis 异常时放行（可用性优先；APISIX 边缘 IP 限流与账号锁定为前置防线）。
 */
@Component
public class RateLimiter {

    private static final Logger log = LoggerFactory.getLogger(RateLimiter.class);

    private final StringRedisTemplate redis;
    private final int authAccountPerMinute;
    private final int accountActionPerMinute;
    private final int phonePerHour;

    public RateLimiter(StringRedisTemplate redis,
                       @Value("${hq.rate-limit.auth-account-per-minute:20}") int authAccountPerMinute,
                       @Value("${hq.rate-limit.account-action-per-minute:60}") int accountActionPerMinute,
                       @Value("${hq.rate-limit.phone-per-hour:10}") int phonePerHour) {
        this.redis = redis;
        this.authAccountPerMinute = authAccountPerMinute;
        this.accountActionPerMinute = accountActionPerMinute;
        this.phonePerHour = phonePerHour;
    }

    public void checkAuthAccount(String username) {
        check("auth:acct:" + normalize(username), authAccountPerMinute, 60);
    }

    public void checkAccountAction(String userId) {
        check("acct:action:" + normalize(userId), accountActionPerMinute, 60);
    }

    public void checkPhone(String phone) {
        check("phone:" + normalize(phone), phonePerHour, 3600);
    }

    private void check(String scope, int limit, long windowSeconds) {
        if (limit <= 0) {
            return;
        }
        long nowMs = System.currentTimeMillis();
        long bucket = nowMs / (windowSeconds * 1000L);
        String key = "rl:" + scope + ":" + bucket;
        try {
            Long n = redis.opsForValue().increment(key);
            if (n != null && n == 1L) {
                redis.expire(key, Duration.ofSeconds(windowSeconds));
            }
            if (n != null && n > limit) {
                long retryAfter = windowSeconds - ((nowMs / 1000L) % windowSeconds);
                throw new RateLimitExceededException(Math.max(1, retryAfter));
            }
        } catch (RateLimitExceededException e) {
            throw e;
        } catch (Exception e) {
            log.warn("rate limiter unavailable, allowing request: {}", e.getClass().getSimpleName());
        }
    }

    private static String normalize(String s) {
        return s == null ? "" : s.trim().toLowerCase(Locale.ROOT);
    }

    public static class RateLimitExceededException extends RuntimeException {
        private final long retryAfterSeconds;

        public RateLimitExceededException(long retryAfterSeconds) {
            super("rate limit exceeded");
            this.retryAfterSeconds = Math.max(1, retryAfterSeconds);
        }

        public long retryAfterSeconds() {
            return retryAfterSeconds;
        }
    }
}
