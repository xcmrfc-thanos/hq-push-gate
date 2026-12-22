package com.hqpush.biz.application;

import com.hqpush.biz.domain.User;
import com.hqpush.biz.domain.UserMapper;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.stereotype.Service;

import java.util.Map;

/**
 * 注册/登录/刷新/登出（POST /auth/register、/auth/login、/auth/refresh、/auth/logout）。
 *
 * 密码策略：BCrypt(cost=12) 新注册；旧 SHA-256 格式在登录成功后自动迁移（rehash）。
 * Token 吊销：logout 同时撤销 access jti 黑名单 + refresh 白名单（见 TokenService）。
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

    /** 兼容旧调用（无 captcha 参数；仅测试/内部使用，captcha provider=none 时等价）。 */
    public Map<String, Object> register(String username, String password) {
        return register(username, password, null, null);
    }

    public Map<String, Object> register(String username, String password, String captchaToken, String clientIp) {
        captcha.verify(captchaToken, clientIp);
        rateLimiter.checkAuthAccount(username);
        if (username == null || !username.matches("^[A-Za-z0-9_.-]{3,64}$")
                || password == null || password.length() < 6) {
            throw new RuleService.BadRequestException("invalid username or password");
        }
        if (users.findByUsername(username) != null) {
            throw new RuleService.BadRequestException("username exists");
        }
        User u = new User();
        // id 由 PostgreSQL uuidv7() 默认值回填
        u.setUsername(username);
        u.setPasswordHash(BCryptHash.of(password));
        try {
            users.insert(u);
        } catch (DuplicateKeyException e) {
            throw new ConflictException("username exists");
        }
        return session(u.getId());
    }

    /** 兼容旧调用（无 captcha 参数）。 */
    public Map<String, Object> login(String username, String password) {
        return login(username, password, null, null);
    }

    public Map<String, Object> login(String username, String password, String captchaToken, String clientIp) {
        captcha.verify(captchaToken, clientIp);
        rateLimiter.checkAuthAccount(username);
        // 账号锁定：窗口内连续失败达阈值后直接拒绝（即使口令正确也需等待解锁）
        loginAttempts.checkLocked(username);
        User u = users.findByUsername(username);
        if (u == null || u.getStatus() != 1 || !BCryptHash.verify(password, u.getPasswordHash())) {
            loginAttempts.recordFailure(username);
            throw new UnauthorizedException("bad credentials");
        }
        // 存量哈希自动升级：旧 SHA-256 格式登录成功后 rehash 为 BCrypt
        if (BCryptHash.needsRehash(u.getPasswordHash())) {
            users.updatePasswordHash(u.getId(), BCryptHash.of(password));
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

    /**
     * 登出：同时吊销传入的 access token（jti 黑名单）和该 uid 的 refresh token（白名单 DEL）。
     * accessToken 可选：前端若已过期可传 null，仅删 refresh 白名单。
     */
    public void logout(String uid, String accessToken) {
        if (accessToken != null) {
            tokens.revokeAccess(accessToken);
        }
        tokens.revokeRefresh(uid);
    }

    private Map<String, Object> session(String uid) {
        // issueRefresh 内部写 Redis 白名单，无需外部再写
        return Map.of(
                "user_id", uid,
                "access_token", tokens.issueAccess(uid),
                "refresh_token", tokens.issueRefresh(uid)
        );
    }

    public static class UnauthorizedException extends RuntimeException {
        public UnauthorizedException(String msg) { super(msg); }
    }

    /** 注册并发唯一键冲突（HTTP 409）。 */
    public static class ConflictException extends RuntimeException {
        public ConflictException(String msg) { super(msg); }
    }
}
