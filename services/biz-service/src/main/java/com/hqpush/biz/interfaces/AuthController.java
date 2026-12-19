package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AuthService;
import com.hqpush.biz.application.ApiResult;

import com.hqpush.biz.application.TokenService;
import com.hqpush.biz.domain.UserMapper;
import jakarta.servlet.http.HttpServletRequest;
import org.springframework.http.HttpStatus;
import org.springframework.web.bind.annotation.*;

import java.util.List;
import java.util.Map;

/** 鉴权入口（POST /api/v1/auth/*，docs/04 §6）。 */
@RestController
@RequestMapping("/api/v1/auth")
public class AuthController {

    private final AuthService auth;
    private final UserMapper users;
    private final TokenService tokens;

    public AuthController(AuthService auth, UserMapper users, TokenService tokens) {
        this.auth = auth;
        this.users = users;
        this.tokens = tokens;
    }

    @PostMapping("/register")
    public Map<String, Object> register(@RequestBody(required = false) Map<String, String> body,
                                        HttpServletRequest http) {
        body = body == null ? Map.of() : body;
        return ok(auth.register(body.get("username"), body.get("password"),
                captchaToken(body), clientIp(http)));
    }

    @PostMapping("/login")
    public Map<String, Object> login(@RequestBody(required = false) Map<String, String> body,
                                     HttpServletRequest http) {
        body = body == null ? Map.of() : body;
        return ok(auth.login(body.get("username"), body.get("password"),
                captchaToken(body), clientIp(http)));
    }

    /** 兼容字段名：captcha_token / captchaToken / turnstile_token / cf-turnstile-response。 */
    static String captchaToken(Map<String, String> body) {
        for (String k : List.of("captcha_token", "captchaToken", "turnstile_token", "cf-turnstile-response")) {
            String v = body.get(k);
            if (v != null && !v.isBlank()) {
                return v;
            }
        }
        return null;
    }

    /** 仅取直连 remoteAddr；XFF 信任链由边缘/网关按可信代理列表处理（docs/ops/anti-abuse.md）。 */
    static String clientIp(HttpServletRequest http) {
        return http == null ? null : http.getRemoteAddr();
    }

    @PostMapping("/refresh")
    public Map<String, Object> refresh(@RequestBody Map<String, String> body) {
        return ok(auth.refresh(body.get("refresh_token")));
    }

    /** 登出：吊销 access jti 黑名单 + refresh 白名单 DEL；access_token 可选。 */
    @PostMapping("/logout")
    public Map<String, Object> logout(@RequestHeader("Authorization") String authorization,
                                      @RequestBody(required = false) Map<String, String> body) {
        String uid = currentUid(authorization);
        // 前端传入当前 access token，以便写 jti 黑名单（已过期可不传）
        String accessToken = authorization != null && authorization.startsWith("Bearer ")
                ? authorization.substring(7) : null;
        auth.logout(uid, accessToken);
        return ok(Map.of("logged_out", true));
    }

    /** 演示辅助：仅用于联调生成 WS token；生产环境不允许。 */
    @GetMapping("/ws-token")
    public Map<String, Object> wsToken(@RequestHeader("Authorization") String authorization) {
        String uid = currentUid(authorization);
        return ok(Map.of("ws_token", tokens.issueAccess(uid)));
    }

    String currentUid(String authorization) {
        if (authorization == null || !authorization.startsWith("Bearer ")) {
            throw new AuthService.UnauthorizedException("missing bearer token");
        }
        try {
            return tokens.verify(authorization.substring(7), "access");
        } catch (Exception e) {
            throw new AuthService.UnauthorizedException("invalid token");
        }
    }

    static Map<String, Object> ok(Map<String, Object> data) {
        return ApiResult.ok(data);
    }

    @ResponseStatus(HttpStatus.UNAUTHORIZED)
    static class Unauthorized extends RuntimeException {}
}
