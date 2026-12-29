package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.ForbiddenException;
import com.hqpush.biz.application.exception.UnauthorizedException;
import com.hqpush.biz.domain.User;
import com.hqpush.biz.infrastructure.persistence.UserMapper;
import com.hqpush.biz.infrastructure.security.InternalTokenService;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.when;

/** AdminGuard RBAC 与内部令牌双路径鉴权单测。 */
class AdminGuardTest {

    private TokenService tokens;
    private UserMapper users;
    private AdminGuard guard;

    @BeforeEach
    void setup() {
        tokens = Mockito.mock(TokenService.class);
        users = Mockito.mock(UserMapper.class);
        guard = new AdminGuard(tokens, users, new InternalTokenService("internal-secret", "older-secret", "dev"));
    }

    private static User user(String id, String name, String role, int status) {
        User u = new User();
        u.setId(id);
        u.setUsername(name);
        u.setRole(role);
        u.setStatus(status);
        return u;
    }

    @Test
    void allowsCurrentAndPreviousInternalTokensAndRejectsWrongToken() {
        assertTrue(guard.requireAdmin(null, "internal-secret").internal());
        assertTrue(guard.requireAdmin(null, "older-secret").internal());
        UnauthorizedException ex = assertThrows(UnauthorizedException.class, () -> guard.requireAdmin(null, "wrong"));
        assertEquals(40103, ex.code());
    }

    @Test
    void enforcesAdminRoleOnJwtPath() {
        when(tokens.verify("tok-admin", "access")).thenReturn("uid-admin");
        when(users.findById("uid-admin")).thenReturn(user("uid-admin", "alice", "ADMIN", 1));
        AdminGuard.Principal p = guard.requireAdmin("Bearer tok-admin", null);
        assertFalse(p.internal());
        assertEquals("alice", p.operator());

        when(tokens.verify("tok-user", "access")).thenReturn("uid-user");
        when(users.findById("uid-user")).thenReturn(user("uid-user", "carol", "USER", 1));
        assertThrows(ForbiddenException.class, () -> guard.requireAdmin("Bearer tok-user", null));

        UnauthorizedException missing = assertThrows(UnauthorizedException.class, () -> guard.requireAdmin(null, null));
        assertEquals(40101, missing.code());
    }
}
