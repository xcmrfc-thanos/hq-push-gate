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

import java.net.InetAddress;
import java.security.SecureRandom;
import java.time.Duration;
import java.util.Arrays;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;

/** 鉴权入口（POST /api/v1/auth/*，docs/04 §6）。 */
@RestController
@RequestMapping("/api/v1/auth")
public class AuthController {

    private static final SecureRandom RNG = new SecureRandom();

    /** 可信代理默认列表：回环 + 私网（APISIX/容器内网）; 生产可用 hq.auth.trusted-proxies 覆盖。 */
    static final String DEFAULT_TRUSTED_PROXIES =
            "127.0.0.1,::1,0:0:0:0:0:0:0:1,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7";

    private final AuthService auth;
    private final TokenService tokens;
    private final boolean prod;
    private final StringRedisTemplate redis;
    private final String trustedProxies;

    /** 兼容旧 4 参构造（含 profile，测试/非 Web 场景可不注入 Redis，ws-ticket 将返回 503）。 */
    @Deprecated
    public AuthController(AuthService auth, UserMapper users, TokenService tokens, String profile) {
        this(auth, tokens, profile, null, DEFAULT_TRUSTED_PROXIES);
    }

    /** 兼容旧 5 参构造（保留 UserMapper 形参以避免外部单测/调用方编译冲突）。 */
    @Deprecated
    public AuthController(AuthService auth, UserMapper users, TokenService tokens,
                          String profile, StringRedisTemplate redis) {
        this(auth, tokens, profile, redis, DEFAULT_TRUSTED_PROXIES);
    }

    @Autowired
    public AuthController(AuthService auth, TokenService tokens,
                          @Value("${hq.profile:dev}") String profile,
                          StringRedisTemplate redis,
                          @Value("${hq.auth.trusted-proxies:" + DEFAULT_TRUSTED_PROXIES + "}") String trustedProxies) {
        this.auth = auth;
        this.tokens = tokens;
        this.prod = "prod".equals(profile);
        this.redis = redis;
        this.trustedProxies = trustedProxies == null || trustedProxies.isBlank()
                ? DEFAULT_TRUSTED_PROXIES : trustedProxies;
    }

    @PostMapping("/register")
    public Map<String, Object> register(@RequestBody(required = false) Map<String, String> body,
                                        HttpServletRequest http) {
        body = body == null ? Map.of() : body;
        return ok(auth.register(body.get("username"), body.get("password"),
                captchaToken(body), resolveClientIp(http)));
    }

    @PostMapping("/login")
    public Map<String, Object> login(@RequestBody(required = false) Map<String, String> body,
                                     HttpServletRequest http) {
        body = body == null ? Map.of() : body;
        return ok(auth.login(body.get("username"), body.get("password"),
                captchaToken(body), resolveClientIp(http)));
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

    /**
     * 仅当直连 remoteAddr 属于可信代理（回环/私网/显式配置）时才解析 XFF/X-Real-IP，
     * 且从右向左跳过可信代理，避免客户端伪造 XFF 首段绕过风控。
     */
    static String clientIp(HttpServletRequest http) {
        return clientIp(http, DEFAULT_TRUSTED_PROXIES);
    }

    String resolveClientIp(HttpServletRequest http) {
        return clientIp(http, trustedProxies);
    }

    static String clientIp(HttpServletRequest http, String trustedProxies) {
        if (http == null) {
            return null;
        }
        String remote = http.getRemoteAddr();
        if (remote == null || remote.isBlank()) {
            return remote;
        }
        String remoteIp = sanitizeIp(remote);
        if (remoteIp == null || !isTrustedProxy(remoteIp, trustedProxies)) {
            return remote;
        }
        String xff = http.getHeader("X-Forwarded-For");
        if (xff != null && !xff.isBlank()) {
            String[] parts = xff.split(",");
            for (int i = parts.length - 1; i >= 0; i--) {
                String candidate = sanitizeIp(parts[i]);
                if (candidate == null) {
                    continue;
                }
                if (!isTrustedProxy(candidate, trustedProxies)) {
                    return candidate;
                }
            }
            for (String part : parts) {
                String candidate = sanitizeIp(part);
                if (candidate != null) {
                    return candidate;
                }
            }
        }
        String realIp = sanitizeIp(http.getHeader("X-Real-IP"));
        if (realIp != null) {
            return realIp;
        }
        return remote;
    }

    private static String sanitizeIp(String raw) {
        if (raw == null) {
            return null;
        }
        String s = raw.trim();
        if (s.length() >= 2 && s.startsWith("\"") && s.endsWith("\"")) {
            s = s.substring(1, s.length() - 1).trim();
        }
        if (s.startsWith("[")) {
            int end = s.indexOf(']');
            if (end > 1) {
                s = s.substring(1, end);
            }
        }
        // IPv4:port（但不误伤 IPv6）
        if (s.indexOf('.') > 0 && s.indexOf(':') > 0 && s.indexOf(':') == s.lastIndexOf(':')) {
            s = s.substring(0, s.indexOf(':'));
        }
        if (s.isEmpty() || s.length() > 64 || !isIpLiteral(s)) {
            return null;
        }
        return s;
    }

    private static boolean isIpLiteral(String s) {
        if (s.matches("\\d{1,3}(\\.\\d{1,3}){3}")) {
            for (String part : s.split("\\.")) {
                if (Integer.parseInt(part) > 255) {
                    return false;
                }
            }
            return true;
        }
        return s.contains(":") && s.matches("[0-9a-fA-F:.]+");
    }

    private static boolean isTrustedProxy(String ip, String proxySpec) {
        if (ip == null || ip.isBlank() || proxySpec == null || proxySpec.isBlank()) {
            return false;
        }
        for (String entry : proxySpec.split(",")) {
            String e = entry.trim();
            if (e.isEmpty()) {
                continue;
            }
            int slash = e.indexOf('/');
            if (slash > 0) {
                if (cidrContains(e.substring(0, slash), parsePrefix(e.substring(slash + 1)), ip)) {
                    return true;
                }
            } else if (sameIp(e, ip)) {
                return true;
            }
        }
        return false;
    }

    private static int parsePrefix(String raw) {
        try {
            return Integer.parseInt(raw.trim());
        } catch (NumberFormatException e) {
            return -1;
        }
    }

    private static boolean sameIp(String a, String b) {
        if (a.equalsIgnoreCase(b)) {
            return true;
        }
        try {
            if (!isIpLiteral(a) || !isIpLiteral(b)) {
                return false;
            }
            return Arrays.equals(InetAddress.getByName(a).getAddress(), InetAddress.getByName(b).getAddress());
        } catch (Exception e) {
            return false;
        }
    }

    private static boolean cidrContains(String network, int prefix, String ip) {
        if (prefix < 0 || !isIpLiteral(network) || !isIpLiteral(ip)) {
            return false;
        }
        try {
            byte[] nb = InetAddress.getByName(network).getAddress();
            byte[] ab = InetAddress.getByName(ip).getAddress();
            if (nb.length != ab.length || prefix > nb.length * 8) {
                return false;
            }
            int fullBytes = prefix / 8;
            int remBits = prefix % 8;
            for (int i = 0; i < fullBytes; i++) {
                if (nb[i] != ab[i]) {
                    return false;
                }
            }
            if (remBits > 0) {
                int mask = (0xFF << (8 - remBits)) & 0xFF;
                return (nb[fullBytes] & mask) == (ab[fullBytes] & mask);
            }
            return true;
        } catch (Exception e) {
            return false;
        }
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

    /**
     * 兼容旧 Controller 的 Bearer JWT 解析入口（保留给同批迁移中的兄弟切片调用）。
     */
    @Deprecated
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
}
