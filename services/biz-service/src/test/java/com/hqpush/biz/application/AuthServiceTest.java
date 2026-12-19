package com.hqpush.biz.application;

import com.hqpush.biz.domain.User;
import com.hqpush.biz.domain.UserMapper;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.Mockito.*;

/** 登录锁定集成（AuthService）+ 失败计数/成功清除。 */
class AuthServiceTest {

    private UserMapper users;
    private TokenService tokens;
    private LoginAttemptService attempts;
    private AuthService auth;

    @BeforeEach
    void setup() {
        users = Mockito.mock(UserMapper.class);
        tokens = Mockito.mock(TokenService.class);
        attempts = Mockito.mock(LoginAttemptService.class);
        auth = new AuthService(users, tokens, attempts);
    }

    private User user(String id, String rawPassword) {
        User u = new User();
        u.setId(id);
        u.setUsername("alice");
        u.setPasswordHash(BCryptHash.of(rawPassword));
        u.setRole("USER");
        u.setStatus(1);
        return u;
    }

    @Test
    void badPasswordRecordsFailureAndRejects() {
        when(users.findByUsername("alice")).thenReturn(user("01900000-0000-7000-8000-000000000001", "secret1"));
        assertThrows(AuthService.UnauthorizedException.class, () -> auth.login("alice", "wrongpass"));
        verify(attempts).checkLocked("alice");
        verify(attempts).recordFailure("alice");
        verify(attempts, never()).clear(anyString());
    }

    @Test
    void lockedAccountRejectedEvenWithCorrectPassword() {
        when(attempts.maxFailures()).thenReturn(5);
        doThrow(new LoginAttemptService.AccountLockedException(600)).when(attempts).checkLocked("alice");
        assertThrows(LoginAttemptService.AccountLockedException.class, () -> auth.login("alice", "secret1"));
        verify(users, never()).findByUsername(anyString());
    }

    @Test
    void successfulLoginClearsFailuresAndIssuesTokens() {
        when(users.findByUsername("alice")).thenReturn(user("01900000-0000-7000-8000-000000000001", "secret1"));
        when(tokens.issueAccess("01900000-0000-7000-8000-000000000001")).thenReturn("access");
        when(tokens.issueRefresh("01900000-0000-7000-8000-000000000001")).thenReturn("refresh");
        Map<String, Object> out = auth.login("alice", "secret1");
        assertEquals("01900000-0000-7000-8000-000000000001", out.get("user_id"));
        assertEquals("access", out.get("access_token"));
        assertEquals("refresh", out.get("refresh_token"));
        verify(attempts).clear("alice");
    }

    @Test
    void refreshRotationReturnsNewTokensAndReuseIsUnauthorized() {
        when(tokens.rotateRefresh("old")).thenReturn(
                new TokenService.Session("uid1", "access2", "refresh2"));
        Map<String, Object> out = auth.refresh("old");
        assertEquals("uid1", out.get("user_id"));
        assertEquals("refresh2", out.get("refresh_token"));

        when(tokens.rotateRefresh("reused")).thenThrow(new TokenService.RefreshReuseException("reuse"));
        var ex = assertThrows(AuthService.UnauthorizedException.class, () -> auth.refresh("reused"));
        assertTrue(ex.getMessage().contains("reuse"));
    }
}
