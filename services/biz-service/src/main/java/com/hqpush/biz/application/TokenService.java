package com.hqpush.biz.application;

import io.jsonwebtoken.Claims;
import io.jsonwebtoken.Jwts;
import io.jsonwebtoken.security.Keys;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Service;

import javax.crypto.SecretKey;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.time.Duration;
import java.util.Date;
import java.util.Map;
import java.util.UUID;

/**
 * JWT 签发、校验与吊销（HS256）。
 * claim 契约（docs/11 §7.1）：sub=uid（UUIDv7 字符串）、uid=UUIDv7 字符串、typ=access|refresh、key=consumer-key、jti=UUID。
 *
 * 吊销策略（修复：原无吊销机制）：
 * - access token：jti 黑名单（Redis key: revoke:access:{jti}，TTL = 剩余有效期）；
 *   正常请求不查 Redis，只有被吊销时才命中。
 * - refresh token：uid → SHA-256(token) 白名单（Redis key: refresh:{uid}）；
 *   每次刷新覆盖写入，退出/改密即 DEL，实现单设备踢出与强制下线。
 */
@Service
public class TokenService {

    private static final String PREFIX_REVOKE  = "revoke:access:";
    private static final String PREFIX_REFRESH = "refresh:";

    private final SecretKey key;
    private final String consumerKey;
    private final Duration accessTtl  = Duration.ofHours(2);
    private final Duration refreshTtl = Duration.ofDays(14);
    private final StringRedisTemplate redis;

    public TokenService(@Value("${hq.jwt.secret:dev-jwt-secret}") String secret,
                        @Value("${hq.jwt.consumer-key:hqweb-key}") String consumerKey,
                        @Value("${hq.profile:dev}") String profile,
                        StringRedisTemplate redis) {
        if ("prod".equals(profile) && (secret == null || secret.isBlank() || "dev-jwt-secret".equals(secret))) {
            throw new IllegalStateException(
                    "hq.profile=prod 要求通过环境变量注入强 hq.jwt.secret（禁止 dev 默认值，docs/12 §1.1 #18）");
        }
        byte[] padded = pad(secret.getBytes(StandardCharsets.UTF_8), 32);
        this.key = Keys.hmacShaKeyFor(padded);
        this.consumerKey = consumerKey;
        this.redis = redis;
    }

    public String issueAccess(String uid) {
        return build(uid, accessTtl, "access");
    }

    /**
     * 签发 refresh token 并写 Redis 白名单（覆盖写，旧 refresh token 立即失效）。
     * 调用方无需再写 Redis，统一在此完成，防止遗漏。
     */
    public String issueRefresh(String uid) {
        String token = build(uid, refreshTtl, "refresh");
        redis.opsForValue().set(PREFIX_REFRESH + uid, sha256(token), refreshTtl);
        return token;
    }

    /** 校验并返回 uid；type 为期望类型（access/refresh）；access 额外检查 jti 黑名单。 */
    public String verify(String token, String type) {
        Claims claims = Jwts.parser().verifyWith(key).build()
                .parseSignedClaims(token).getPayload();
        if (!type.equals(claims.get("typ", String.class))) {
            throw new IllegalArgumentException("token type mismatch");
        }
        if ("access".equals(type)) {
            String jti = claims.get("jti", String.class);
            if (jti != null && Boolean.TRUE.equals(redis.hasKey(PREFIX_REVOKE + jti))) {
                throw new IllegalArgumentException("token revoked");
            }
        }
        String uid = claims.getSubject();
        if (uid == null || uid.isBlank()) {
            throw new IllegalArgumentException("missing uid");
        }
        return uid;
    }

    /**
     * 校验 refresh token 并做白名单比对（返回 uid）；比对失败抛异常（token 已吊销或已轮换）。
     * 不在此处删除白名单，由 AuthService.refresh() 在签发新 token 时覆盖写入（issueRefresh 内完成）。
     */
    public String verifyRefresh(String token) {
        Claims claims = Jwts.parser().verifyWith(key).build()
                .parseSignedClaims(token).getPayload();
        if (!"refresh".equals(claims.get("typ", String.class))) {
            throw new IllegalArgumentException("token type mismatch");
        }
        String uid = claims.getSubject();
        if (uid == null || uid.isBlank()) {
            throw new IllegalArgumentException("missing uid");
        }
        String stored = redis.opsForValue().get(PREFIX_REFRESH + uid);
        if (stored == null || !stored.equals(sha256(token))) {
            throw new IllegalArgumentException("refresh token revoked or rotated");
        }
        return uid;
    }

    /** 吊销 access token（logout / 改密后调用）；TTL 对齐剩余有效期，不延长。 */
    public void revokeAccess(String token) {
        try {
            Claims claims = Jwts.parser().verifyWith(key).build()
                    .parseSignedClaims(token).getPayload();
            String jti = claims.get("jti", String.class);
            if (jti == null) return;
            long remaining = claims.getExpiration().getTime() - System.currentTimeMillis();
            if (remaining > 0) {
                redis.opsForValue().set(PREFIX_REVOKE + jti, "1", Duration.ofMillis(remaining));
            }
        } catch (Exception ignored) { /* 已过期无需吊销 */ }
    }

    /** 吊销 refresh token（logout / 改密 / 被踢出时调用）。 */
    public void revokeRefresh(String uid) {
        redis.delete(PREFIX_REFRESH + uid);
    }

    private String build(String uid, Duration ttl, String type) {
        return Jwts.builder()
                .subject(uid)
                .claims(Map.of("typ", type, "uid", uid, "key", consumerKey,
                        "jti", UUID.randomUUID().toString()))
                .issuedAt(new Date())
                .expiration(new Date(System.currentTimeMillis() + ttl.toMillis()))
                .signWith(key)
                .compact();
    }

    /** HS256 要求至少 256 位密钥。 */
    private static byte[] pad(byte[] raw, int min) {
        if (raw.length >= min) return raw;
        byte[] out = new byte[min];
        System.arraycopy(raw, 0, out, 0, raw.length);
        for (int i = raw.length; i < min; i++) out[i] = '0';
        return out;
    }

    private static String sha256(String input) {
        try {
            MessageDigest md = MessageDigest.getInstance("SHA-256");
            byte[] d = md.digest(input.getBytes(StandardCharsets.UTF_8));
            return java.util.HexFormat.of().formatHex(d);
        } catch (Exception e) {
            throw new IllegalStateException(e);
        }
    }
}
