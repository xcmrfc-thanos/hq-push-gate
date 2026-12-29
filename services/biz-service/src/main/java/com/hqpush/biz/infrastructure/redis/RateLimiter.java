package com.hqpush.biz.infrastructure.redis;

import com.hqpush.biz.application.exception.RateLimitExceededException;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Component;

import java.util.Locale;

/**
 * Redis 固定窗口限流器（覆盖鉴权账号、账号敏感操作与手机号绑定三个维度）。
 *
 * <p>Redis 不可用时记录告警并放行，避免缓存抖动导致全站不可用。</p>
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
            Long n = RedisAtomicCounter.incrWithTtl(redis, key, windowSeconds);
            if (n != null && n > limit) {
                long retryAfter = windowSeconds - ((nowMs / 1000L) % windowSeconds);
                throw new RateLimitExceededException(Math.max(1L, retryAfter));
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
}
