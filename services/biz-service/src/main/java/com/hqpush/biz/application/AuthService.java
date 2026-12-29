package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.ConflictException;
import com.hqpush.biz.application.exception.UnauthorizedException;
import com.hqpush.biz.domain.User;
import com.hqpush.biz.infrastructure.client.CaptchaVerifier;
import com.hqpush.biz.infrastructure.persistence.UserMapper;
import com.hqpush.biz.infrastructure.redis.RateLimiter;
import com.hqpush.biz.infrastructure.security.BCryptHash;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.stereotype.Service;

import java.util.Map;

/**
 * 用户注册、登录、会话刷新与登出用例（纯 BCrypt 口令校验 + 未知账号恒时校验防枚举）。
 */
@Service
public class AuthService {

    private final UserMapper users;
    private final TokenService tokens;
    private final LoginAttemptService loginAttempts;
    private final RateLimiter rateLimiter;
    private final CaptchaVerifier captcha;

    public AuthService(UserMapper users, TokenService tokens, LoginAttemptService loginAttempts,
                       RateLimiter rateLimiter, CaptchaVerifier captcha) {
        this.users = users;
        this.tokens = tokens;
        this.loginAttempts = loginAttempts;
        this.rateLimiter = rateLimiter;
        this.captcha = captcha;
    }

    public Map<String, Object> register(String username, String password, String captchaToken, String clientIp) {
        captcha.verify(captchaToken, clientIp);
        rateLimiter.checkAuthAccount(username);
        if (username == null || !username.matches("^[A-Za-z0-9_.-]{3,64}$")
                || password == null || password.length() < 6) {
            throw new BadRequestException("invalid username or password");
        }
        if (users.findByUsername(username) != null) {
            throw new ConflictException("username exists");
        }
        User u = new User();
        u.setUsername(username);
        u.setPasswordHash(BCryptHash.of(password));
        try {
            users.insert(u);
        } catch (DuplicateKeyException e) {
            throw new ConflictException("username exists");
        }
        return session(u.getId());
    }

    public Map<String, Object> login(String username, String password, String captchaToken, String clientIp) {
        captcha.verify(captchaToken, clientIp);
        rateLimiter.checkAuthAccount(username);
        loginAttempts.checkLocked(username);
        User u = users.findByUsername(username);
        // 恒定时间防护：未知或禁用账号同样执行完整 BCrypt 校验，消除用户名枚举计时侧信道
        String targetHash = (u != null && u.getPasswordHash() != null)
                ? u.getPasswordHash() : BCryptHash.DUMMY_HASH;
        boolean passwordOk = BCryptHash.verify(password, targetHash);
        if (u == null || u.getStatus() != 1 || !passwordOk) {
            loginAttempts.recordFailure(username);
            throw new UnauthorizedException("bad credentials");
        }
        loginAttempts.clear(username);
        return session(u.getId());
    }

    public Map<String, Object> refresh(String refreshToken) {
        try {
            TokenService.Session s = tokens.rotateRefresh(refreshToken);
            return Map.of(
                    "user_id", s.uid(),
                    "access_token", s.accessToken(),
                    "refresh_token", s.refreshToken());
        } catch (TokenService.RefreshReuseException e) {
            throw new UnauthorizedException("refresh token reuse detected");
        } catch (Exception e) {
            throw new UnauthorizedException("invalid refresh token");
        }
    }

    public void logout(String uid, String accessToken) {
        if (accessToken != null && !accessToken.isBlank()) {
            tokens.revokeAccess(accessToken);
        }
        tokens.revokeRefresh(uid);
    }

    private Map<String, Object> session(String uid) {
        return Map.of(
                "user_id", uid,
                "access_token", tokens.issueAccess(uid),
                "refresh_token", tokens.issueRefresh(uid));
    }
}
