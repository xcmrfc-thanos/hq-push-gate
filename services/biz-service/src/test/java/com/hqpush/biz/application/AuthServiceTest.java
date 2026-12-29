package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.ConflictException;
import com.hqpush.biz.application.exception.RateLimitExceededException;
import com.hqpush.biz.application.exception.UnauthorizedException;
import com.hqpush.biz.domain.User;
import com.hqpush.biz.infrastructure.client.CaptchaVerifier;
import com.hqpush.biz.infrastructure.persistence.UserMapper;
import com.hqpush.biz.infrastructure.redis.RateLimiter;
import com.hqpush.biz.infrastructure.security.BCryptHash;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;
import org.springframework.dao.DuplicateKeyException;

import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.Mockito.*;

/** AuthService 单测：未知用户恒时 BCrypt 校验、重名统一 409、登录锁定与令牌轮换。 */
class AuthServiceTest {

    private UserMapper users;
    private TokenService tokens;
    private LoginAttemptService attempts;
    private RateLimiter rateLimiter;
    private CaptchaVerifier captcha;
    private AuthService auth;

    @BeforeEach
    void setup() {
        users = Mockito.mock(UserMapper.class);
        tokens = Mockito.mock(TokenService.class);
        attempts = Mockito.mock(LoginAttemptService.class);
        rateLimiter = Mockito.mock(RateLimiter.class);
        captcha = Mockito.mock(CaptchaVerifier.class);
        auth = new AuthService(users, tokens, attempts, rateLimiter, captcha);
    }

    private static User user(String id, String rawPassword) {
        User u = new User();
        u.setId(id);
        u.setUsername("alice");
        u.setPasswordHash(BCryptHash.of(rawPassword));
        u.setRole("USER");
        u.setStatus(1);
        return u;
    }

    @Test
    void duplicateUsernameConsistentlyThrows409Conflict() {
        when(users.findByUsername("alice")).thenReturn(user("u-1", "secret1"));
        assertThrows(ConflictException.class, () -> auth.register("alice", "secret1", "cap", "1.1.1.1"));

        when(users.findByUsername("bob")).thenReturn(null);
        doThrow(new DuplicateKeyException("dup")).when(users).insert(any(User.class));
        assertThrows(ConflictException.class, () -> auth.register("bob", "secret1", "cap", "1.1.1.1"));
    }

    @Test
    void unknownUserAndBadPasswordRecordFailureAndReject() {
        when(users.findByUsername("ghost")).thenReturn(null);
        assertThrows(UnauthorizedException.class, () -> auth.login("ghost", "secret1", null, null));
        verify(attempts).recordFailure("ghost");

        when(users.findByUsername("alice")).thenReturn(user("u-1", "secret1"));
        assertThrows(UnauthorizedException.class, () -> auth.login("alice", "wrongpass", null, null));
        verify(attempts).recordFailure("alice");
    }

    @Test
    void successfulLoginAndLockedOrCaptchaFailurePaths() {
        when(users.findByUsername("alice")).thenReturn(user("u-1", "secret1"));
        when(tokens.issueAccess("u-1")).thenReturn("access");
        when(tokens.issueRefresh("u-1")).thenReturn("refresh");
        Map<String, Object> out = auth.login("alice", "secret1", "cap", "1.2.3.4");
        assertEquals("u-1", out.get("user_id"));
        verify(attempts).clear("alice");

        doThrow(new RateLimitExceededException("locked", 600)).when(attempts).checkLocked("locked");
        assertThrows(RateLimitExceededException.class, () -> auth.login("locked", "secret1", null, null));

        doThrow(new BadRequestException("captcha failed")).when(captcha).verify("bad", "1.2.3.4");
        assertThrows(BadRequestException.class, () -> auth.login("alice", "secret1", "bad", "1.2.3.4"));
    }

    @Test
    void refreshRotationAndReuseHandling() {
        when(tokens.rotateRefresh("old")).thenReturn(new TokenService.Session("u-1", "a2", "r2"));
        Map<String, Object> out = auth.refresh("old");
        assertEquals("r2", out.get("refresh_token"));

        when(tokens.rotateRefresh("reused")).thenThrow(new TokenService.RefreshReuseException("reuse"));
        assertThrows(UnauthorizedException.class, () -> auth.refresh("reused"));
    }
}
