package com.hqpush.biz.application;

import com.hqpush.biz.domain.User;
import com.hqpush.biz.domain.UserMapper;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.when;

/** RBAC：ADMIN 用户可访问，USER 403，内部口令保留，多管理员账号各自身份。 */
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

    private User user(String id, String name, String role, int status) {
        User u = new User();
        u.setId(id);
        u.setUsername(name);
        u.setRole(role);
        u.setStatus(status);
        return u;
    }

    @Test
    void validInternalTokenAllowedAsInternalOperator() {
        var p = guard.requireAdmin(null, "internal-secret");
        assertTrue(p.internal());
        assertEquals(AdminGuard.INTERNAL_OPERATOR, p.operator());
    }

    @Test
    void previousInternalTokenAllowedDuringGraceRotation() {
        var p = guard.requireAdmin(null, "older-secret");
        assertTrue(p.internal());
    }

    @Test
    void wrongInternalTokenRejected40103() {
        var ex = assertThrows(AdminGuard.UnauthorizedException.class,
                () -> guard.requireAdmin(null, "wrong"));
        assertEquals(40103, ex.code());
    }

    @Test
    void adminJwtPrincipalUsesUsernameAsOperator() {
        when(tokens.verify("tok-admin", "access")).thenReturn("uid-admin");
        when(users.findById("uid-admin")).thenReturn(user("uid-admin", "alice", "ADMIN", 1));
        var p = guard.requireAdmin("Bearer tok-admin", null);
        assertFalse(p.internal());
        assertEquals("alice", p.operator());
        assertEquals("ADMIN", p.role());
    }

    @Test
    void secondAdminAccountAlsoAllowed() {
        when(tokens.verify("tok-admin2", "access")).thenReturn("uid-admin2");
        when(users.findById("uid-admin2")).thenReturn(user("uid-admin2", "bob", "ADMIN", 1));
        assertEquals("bob", guard.requireAdmin("Bearer tok-admin2", null).operator());
    }

    @Test
    void normalUserJwtForbidden403() {
        when(tokens.verify("tok-user", "access")).thenReturn("uid-user");
        when(users.findById("uid-user")).thenReturn(user("uid-user", "carol", "USER", 1));
        assertThrows(AdminGuard.ForbiddenException.class,
                () -> guard.requireAdmin("Bearer tok-user", null));
    }

    @Test
    void missingCredentialsRejected40101() {
        var ex = assertThrows(AdminGuard.UnauthorizedException.class,
                () -> guard.requireAdmin(null, null));
        assertEquals(40101, ex.code());
    }
}
