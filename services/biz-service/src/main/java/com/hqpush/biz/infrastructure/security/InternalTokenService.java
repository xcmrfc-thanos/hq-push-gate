package com.hqpush.biz.infrastructure.security;

import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Component;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;

/**
 * 内部服务共享令牌（{@code X-Internal-Token}）校验与双令牌平滑轮换组件。
 *
 * <p>采用恒定时间字节比对；生产环境启动门禁禁止空值或默认开发口令。</p>
 */
@Component
public class InternalTokenService {

    public static final String DEV_DEFAULT = "dev-internal-token";

    private final String current;
    private final String previous;

    public InternalTokenService(@Value("${hq.internal.token:dev-internal-token}") String current,
                                @Value("${hq.internal.previous-token:}") String previous,
                                @Value("${hq.profile:dev}") String profile) {
        String cur = current == null ? "" : current.trim();
        String prev = previous == null ? "" : previous.trim();
        if ("prod".equals(profile)) {
            if (cur.isEmpty() || DEV_DEFAULT.equals(cur)) {
                throw new IllegalStateException("prod requires non-default HQ_INTERNAL_TOKEN");
            }
            if (DEV_DEFAULT.equals(prev)) {
                throw new IllegalStateException("prod forbids default HQ_INTERNAL_TOKEN_PREVIOUS");
            }
        }
        this.current = cur;
        this.previous = prev;
    }

    public String current() {
        return current;
    }

    public boolean matches(String candidate) {
        if (candidate == null || candidate.isBlank()) {
            return false;
        }
        return constantTimeEquals(current, candidate)
                || (!previous.isBlank() && constantTimeEquals(previous, candidate));
    }

    private static boolean constantTimeEquals(String expected, String actual) {
        if (expected.isEmpty()) {
            return false;
        }
        return MessageDigest.isEqual(
                expected.getBytes(StandardCharsets.UTF_8),
                actual.getBytes(StandardCharsets.UTF_8));
    }
}
