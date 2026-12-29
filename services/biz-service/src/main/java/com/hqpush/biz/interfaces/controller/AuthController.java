package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.AuthService;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.interfaces.dto.ApiResult;
import com.hqpush.biz.interfaces.dto.AuthDtos;
import jakarta.servlet.http.HttpServletRequest;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.dao.DataAccessException;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestHeader;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

import java.net.InetAddress;
import java.security.SecureRandom;
import java.time.Duration;
import java.util.Arrays;
import java.util.HexFormat;
import java.util.Map;
import java.util.regex.Pattern;

/**
 * 用户身份认证接口（注册、登录、会话轮换、登出与一次性 WebSocket 票据签发）。
 */
@RestController
@RequestMapping("/api/v1/auth")
public class AuthController {

    private static final SecureRandom RNG = new SecureRandom();
    private static final Pattern IPV4_PATTERN = Pattern.compile("\\d{1,3}(\\.\\d{1,3}){3}");
    private static final Pattern IPV6_PATTERN = Pattern.compile("[0-9a-fA-F:.]+");
    private static final Pattern DOT_PATTERN = Pattern.compile("\\.");

    public static final String DEFAULT_TRUSTED_PROXIES =
            "127.0.0.1,::1,0:0:0:0:0:0:0:1,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7";

    private final AuthService auth;
    private final StringRedisTemplate redis;
    private final String trustedProxies;

    public AuthController(AuthService auth,
                          StringRedisTemplate redis,
                          @Value("${hq.auth.trusted-proxies:" + DEFAULT_TRUSTED_PROXIES + "}") String trustedProxies) {
        this.auth = auth;
        this.redis = redis;
        this.trustedProxies = (trustedProxies == null || trustedProxies.isBlank())
                ? DEFAULT_TRUSTED_PROXIES : trustedProxies;
    }

    @PostMapping("/register")
    public Map<String, Object> register(@RequestBody(required = false) AuthDtos.AuthRequest body,
                                        HttpServletRequest http) {
        String username = body == null ? null : body.username();
        String password = body == null ? null : body.password();
        String captcha = body == null ? null : body.captchaToken();
        return ApiResult.ok(auth.register(username, password, captcha, resolveClientIp(http)));
    }

    @PostMapping("/login")
    public Map<String, Object> login(@RequestBody(required = false) AuthDtos.AuthRequest body,
                                     HttpServletRequest http) {
        String username = body == null ? null : body.username();
        String password = body == null ? null : body.password();
        String captcha = body == null ? null : body.captchaToken();
        return ApiResult.ok(auth.login(username, password, captcha, resolveClientIp(http)));
    }

    @PostMapping("/refresh")
    public Map<String, Object> refresh(@RequestBody AuthDtos.RefreshRequest body) {
        return ApiResult.ok(auth.refresh(body == null ? null : body.refreshToken()));
    }

    @PostMapping("/logout")
    public Map<String, Object> logout(@CurrentUserId String uid,
                                      @RequestHeader(value = "Authorization", required = false) String authorization) {
        String accessToken = (authorization != null && authorization.startsWith("Bearer "))
                ? authorization.substring(7) : null;
        auth.logout(uid, accessToken);
        return ApiResult.ok(Map.of("logged_out", true));
    }

    /** 签发 60 秒一次性 WebSocket 连接票据（写入 {@code open:ws:{ticket}}，供 ws-gateway 原子核销）。 */
    @PostMapping("/ws-ticket")
    public ResponseEntity<Map<String, Object>> wsTicket(@CurrentUserId String uid) {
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
        return ResponseEntity.ok(ApiResult.ok(Map.of("ticket", ticket, "expires_in", 60)));
    }

    String resolveClientIp(HttpServletRequest http) {
        return clientIp(http, trustedProxies);
    }

    /** 仅在直连来源属于可信代理时解析 XFF/X-Real-IP，并从右向左跳过代理链防伪造。 */
    public static String clientIp(HttpServletRequest http) {
        return clientIp(http, DEFAULT_TRUSTED_PROXIES);
    }

    public static String clientIp(HttpServletRequest http, String trustedProxies) {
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
                if (candidate != null && !isTrustedProxy(candidate, trustedProxies)) {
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
        return realIp != null ? realIp : remote;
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
        if (s.indexOf('.') > 0 && s.indexOf(':') > 0 && s.indexOf(':') == s.lastIndexOf(':')) {
            s = s.substring(0, s.indexOf(':'));
        }
        return (s.isEmpty() || s.length() > 64 || !isIpLiteral(s)) ? null : s;
    }

    private static boolean isIpLiteral(String s) {
        if (IPV4_PATTERN.matcher(s).matches()) {
            for (String part : DOT_PATTERN.split(s)) {
                if (Integer.parseInt(part) > 255) {
                    return false;
                }
            }
            return true;
        }
        return s.contains(":") && IPV6_PATTERN.matcher(s).matches();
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
}
