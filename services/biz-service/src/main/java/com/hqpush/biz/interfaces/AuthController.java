package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AuthService;
import com.hqpush.biz.application.ApiResult;

import com.hqpush.biz.application.TokenService;
import com.hqpush.biz.domain.UserMapper;
import jakarta.servlet.http.HttpServletRequest;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.dao.DataAccessException;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.*;

import java.security.SecureRandom;
import java.time.Duration;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;

/** 鉴权入口（POST /api/v1/auth/*，docs/04 §6）。 */
@RestController
@RequestMapping("/api/v1/auth")
public class AuthController {

    private static final SecureRandom RNG = new SecureRandom();

    private final AuthService auth;
    private final UserMapper users;
    private final TokenService tokens;
    private final boolean prod;
    private final StringRedisTemplate redis;

    /** 兼容旧 4 参构造（含 profile，测试/非 Web 场景可不注入 Redis，ws-ticket 将返回 503）。 */
    public AuthController(AuthService auth, UserMapper users, TokenService tokens,
                          @Value("${hq.profile:dev}") String profile) {
        this(auth, users, tokens, profile, null);
    }

    @Autowired
    public AuthController(AuthService auth, UserMapper users, TokenService tokens,
                          @Value("${hq.profile:dev}") String profile,
                          StringRedisTemplate redis) {
        this.auth = auth;
        this.users = users;
        this.tokens = tokens;
        this.prod = "prod".equals(profile);
        this.redis = redis;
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

    /** Web 端一次性 WS 票据：校验 access JWT 后写 open:ws:{ticket}→uid（TTL 60s），
     *  复用 ws-gateway TicketAuth 的 GETDEL 一次性核销通道，避免长效 JWT 进 URL Query。 */
    @PostMapping("/ws-ticket")
    public ResponseEntity<Map<String, Object>> wsTicket(@RequestHeader("Authorization") String authorization) {
        String uid = currentUid(authorization);
        if (redis == null) {
            return ResponseEntity.status(HttpStatus.SERVICE_UNAVAILABLE)
                    .body(ApiResult.err(50300, "ws ticket store unavailable"));
        }
        byte[] raw = new byte[16];
        RNG.nextBytes(raw);
        String ticket = "tk_" + HexFormat.of().formatHex(raw);
        try {
            redis.opsForValue().set("open:ws:" + ticket, uid, Duration.ofSeconds(60));
        } catch (DataAccessException e) {
            return ResponseEntity.status(HttpStatus.SERVICE_UNAVAILABLE)
                    .body(ApiResult.err(50300, "ws ticket store unavailable"));
        }
        return ResponseEntity.ok(ok(Map.of("ticket", ticket, "expires_in", 60)));
    }

    /** 演示辅助：仅用于联调生成 WS token；生产环境直接 403（code 40301）。 */
    @GetMapping("/ws-token")
    public ResponseEntity<Map<String, Object>> wsToken(@RequestHeader("Authorization") String authorization) {
        if (prod) {
            return ResponseEntity.status(HttpStatus.FORBIDDEN)
                    .body(ApiResult.err(40301, "ws-token disabled in prod"));
        }
        String uid = currentUid(authorization);
        return ResponseEntity.ok(ok(Map.of("ws_token", tokens.issueAccess(uid))));
    }

    String currentUid(String authorization) {
        if (authorization == null || !authorization.startsWith("Bearer ")) {
            throw new AuthService.UnauthorizedException("missing bearer token");
        }
        try {
            return tokens.verify(authorization.substring(7), "access");
        } catch (DataAccessException e) {
            throw new DependencyUnavailableException("auth dependency unavailable");
        } catch (Exception e) {
            throw new AuthService.UnauthorizedException("invalid token");
        }
    }

    /** Redis/令牌存储不可用（区别于 JWT 非法，避免瞬断踢用户下线；HTTP 503）。 */
    public static class DependencyUnavailableException extends RuntimeException {
        public DependencyUnavailableException(String msg) { super(msg); }
    }

    static Map<String, Object> ok(Map<String, Object> data) {
        return ApiResult.ok(data);
    }

    @ResponseStatus(HttpStatus.UNAUTHORIZED)
    static class Unauthorized extends RuntimeException {}
}
