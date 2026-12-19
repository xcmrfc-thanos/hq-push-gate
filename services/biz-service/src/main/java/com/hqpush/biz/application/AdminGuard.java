package com.hqpush.biz.application;

import com.hqpush.biz.domain.User;
import com.hqpush.biz.domain.UserMapper;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Component;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;

/**
 * 运维管理面统一鉴权（/api/v1/admin/*，docs/11 §4/§7.3）。
 * 支持两条路径：
 * 1. Authorization: Bearer &lt;access token&gt; + user.role=ADMIN（多管理员各自账号，操作人=username，可审计）；
 * 2. 共享内部口令 X-Internal-Token（apps/admin 与内网运维保留，操作人=internal-token）。
 * 非 ADMIN 用户一律 403；缺失/无效凭据 401。
 */
@Component
public class AdminGuard {

    public static final String ROLE_ADMIN = "ADMIN";
    public static final String INTERNAL_OPERATOR = "internal-token";

    private final TokenService tokens;
    private final UserMapper users;
    private final String internalToken;

    public AdminGuard(TokenService tokens, UserMapper users,
                      @Value("${hq.internal.token:dev-internal-token}") String internalToken) {
        this.tokens = tokens;
        this.users = users;
        this.internalToken = internalToken == null ? "" : internalToken;
    }

    public record Principal(String operator, String userId, String role, boolean internal) {
    }

    public Principal requireAdmin(String authorization, String internalTokenHeader) {
        if (internalTokenHeader != null && !internalTokenHeader.isBlank()) {
            if (tokenMatches(internalTokenHeader)) {
                return new Principal(INTERNAL_OPERATOR, null, ROLE_ADMIN, true);
            }
            if (authorization == null || authorization.isBlank()) {
                throw new UnauthorizedException(40103, "invalid internal token");
            }
        }
        if (authorization == null || !authorization.startsWith("Bearer ")) {
            throw new UnauthorizedException(40101, "missing bearer token or internal token");
        }
        String uid;
        try {
            uid = tokens.verify(authorization.substring(7), "access");
        } catch (Exception e) {
            throw new UnauthorizedException(40101, "invalid access token");
        }
        User u = users.findById(uid);
        if (u == null || u.getStatus() != 1) {
            throw new UnauthorizedException(40101, "user not found or disabled");
        }
        if (!ROLE_ADMIN.equalsIgnoreCase(u.getRole())) {
            throw new ForbiddenException("admin role required");
        }
        String operator = (u.getUsername() == null || u.getUsername().isBlank()) ? uid : u.getUsername();
        return new Principal(operator, u.getId(), ROLE_ADMIN, false);
    }

    private boolean tokenMatches(String candidate) {
        if (internalToken.isBlank()) {
            return false;
        }
        return MessageDigest.isEqual(internalToken.getBytes(StandardCharsets.UTF_8),
                candidate.getBytes(StandardCharsets.UTF_8));
    }

    public static class UnauthorizedException extends RuntimeException {
        private final int code;

        public UnauthorizedException(int code, String msg) {
            super(msg);
            this.code = code;
        }

        public int code() {
            return code;
        }
    }

    public static class ForbiddenException extends RuntimeException {
        public ForbiddenException(String msg) {
            super(msg);
        }
    }
}
