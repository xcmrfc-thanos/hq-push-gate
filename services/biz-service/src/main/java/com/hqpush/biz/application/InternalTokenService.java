package com.hqpush.biz.application;

import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Component;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;

/**
 * 内部服务共享令牌（X-Internal-Token）校验与双令牌轮换：
 * - HQ_INTERNAL_TOKEN 为当前签发/发送令牌；
 * - HQ_INTERNAL_TOKEN_PREVIOUS 为灰度期仍接受的旧令牌（可选，轮换完成移除）；
 * - 恒时比较；prod 下禁止空值或 dev 默认值启动（docs/11 §7.3）。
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
                throw new IllegalStateException(
                        "hq.profile=prod 要求注入 HQ_INTERNAL_TOKEN（禁止 dev 默认值，docs/11 §7.3）");
            }
            if (DEV_DEFAULT.equals(prev)) {
                throw new IllegalStateException(
                        "hq.profile=prod 禁止 HQ_INTERNAL_TOKEN_PREVIOUS 使用 dev 默认值");
            }
        }
        this.current = cur;
        this.previous = prev;
    }

    /** 当前令牌（出站调用与新增部署使用）。 */
    public String current() {
        return current;
    }

    /** 当前或灰度旧令牌均可通过入站校验。 */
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
        return MessageDigest.isEqual(expected.getBytes(StandardCharsets.UTF_8),
                actual.getBytes(StandardCharsets.UTF_8));
    }
}
