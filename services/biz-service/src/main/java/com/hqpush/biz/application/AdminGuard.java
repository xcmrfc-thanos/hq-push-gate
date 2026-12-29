package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.ForbiddenException;
import com.hqpush.biz.application.exception.UnauthorizedException;
import com.hqpush.biz.domain.User;
import com.hqpush.biz.infrastructure.persistence.UserMapper;
import com.hqpush.biz.infrastructure.security.InternalTokenService;
import org.springframework.stereotype.Component;

/**
 * 运维管理面统一鉴权守卫（支持管理员 Bearer JWT 与内网共享 {@code X-Internal-Token} 双路径）。
 */
@Component
public class AdminGuard {

    public static final String ROLE_ADMIN = "ADMIN";
    public static final String INTERNAL_OPERATOR = "internal-token";

    private final TokenService tokens;
    private final UserMapper users;
    private final InternalTokenService internalTokens;

    public AdminGuard(TokenService tokens, UserMapper users, InternalTokenService internalTokens) {
        this.tokens = tokens;
        this.users = users;
        this.internalTokens = internalTokens;
    }

    public record Principal(String operator, String userId, String role, boolean internal) {
    }

    public Principal requireAdmin(String authorization, String internalTokenHeader) {
        if (internalTokenHeader != null && !internalTokenHeader.isBlank()) {
            if (internalTokens.matches(internalTokenHeader)) {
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
}
