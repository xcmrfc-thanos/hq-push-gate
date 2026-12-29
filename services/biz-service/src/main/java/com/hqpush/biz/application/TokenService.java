package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.infrastructure.security.JwtKeyRing;
import io.jsonwebtoken.Claims;
import io.jsonwebtoken.Jwts;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.script.DefaultRedisScript;
import org.springframework.data.redis.core.script.RedisScript;
import org.springframework.stereotype.Service;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.time.Duration;
import java.util.Date;
import java.util.HashMap;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import java.util.UUID;

/**
 * JWT 令牌签发、校验、单次使用刷新轮换与吊销服务（HS256 + 强制 {@code kid}/{@code fid}）。
 *
 * <p>Refresh 令牌采用 {@code refresh:{uid} = sha256(token)|fid} 单次轮换；重用或并发提交时吊销整族会话。</p>
 */
@Service
public class TokenService {

    private static final Logger log = LoggerFactory.getLogger(TokenService.class);

    private static final String PREFIX_REVOKE = "revoke:access:";
    private static final String PREFIX_REFRESH = "refresh:";
    private static final String PREFIX_REFRESH_REVOKED = "refresh:revoked:";
    private static final String PREFIX_USER_DELETED = "auth:deleted:";
    private static final String PREFIX_USER_DISABLED = "auth:disabled:";

    private static final RedisScript<Long> ROTATE_SCRIPT = new DefaultRedisScript<>(
            "local cur = redis.call('GET', KEYS[1]) "
                    + "if not cur then return 0 end "
                    + "if cur == ARGV[1] then "
                    + "  redis.call('SET', KEYS[1], ARGV[2], 'EX', tonumber(ARGV[3])) "
                    + "  return 1 "
                    + "end "
                    + "return 2",
            Long.class);

    private final JwtKeyRing keyRing;
    private final String consumerKey;
    private final Duration accessTtl = Duration.ofHours(2);
    private final Duration refreshTtl = Duration.ofDays(14);
    private final StringRedisTemplate redis;

    public TokenService(@Value("${hq.jwt.secret:dev-jwt-secret}") String secret,
                        @Value("${hq.jwt.key-id:k1}") String keyId,
                        @Value("${hq.jwt.keys:}") String keysSpec,
                        @Value("${hq.jwt.previous-secret:}") String previousSecret,
                        @Value("${hq.jwt.previous-key-id:k0}") String previousKeyId,
                        @Value("${hq.jwt.consumer-key:hqweb-key}") String consumerKey,
                        @Value("${hq.profile:dev}") String profile,
                        StringRedisTemplate redis,
                        ObjectMapper objectMapper) {
        this.keyRing = new JwtKeyRing(
                keysSpec, secret, keyId, previousSecret, previousKeyId, profile, objectMapper);
        this.consumerKey = consumerKey;
        this.redis = redis;
    }

    public String issueAccess(String uid) {
        return build(uid, accessTtl, "access", null);
    }

    public String issueRefresh(String uid) {
        String fid = UUID.randomUUID().toString();
        String token = build(uid, refreshTtl, "refresh", fid);
        redis.opsForValue().set(PREFIX_REFRESH + uid, sha256(token) + "|" + fid, refreshTtl);
        return token;
    }

    public String verify(String token, String type) {
        Claims claims = keyRing.parse(token);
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
        if (isBlocked(uid)) {
            throw new IllegalArgumentException("account deleted or disabled");
        }
        return uid;
    }

    public String verifyRefresh(String token) {
        Claims claims = keyRing.parse(token);
        if (!"refresh".equals(claims.get("typ", String.class))) {
            throw new IllegalArgumentException("token type mismatch");
        }
        String uid = claims.getSubject();
        if (uid == null || uid.isBlank()) {
            throw new IllegalArgumentException("missing uid");
        }
        if (isBlocked(uid)) {
            throw new IllegalArgumentException("account deleted or disabled");
        }
        String fid = claims.get("fid", String.class);
        if (fid == null || fid.isBlank()) {
            throw new IllegalArgumentException("missing refresh session family");
        }
        String stored = redis.opsForValue().get(PREFIX_REFRESH + uid);
        if (stored == null) {
            throw new IllegalArgumentException("refresh token revoked or rotated");
        }
        if (!stored.equals(sha256(token) + "|" + fid)) {
            throw new RefreshReuseException("refresh token reuse detected");
        }
        return uid;
    }

    /** 单次使用 refresh 轮换；缺失 {@code fid} 或重用旧令牌一律拒绝并吊销整族会话。 */
    public Session rotateRefresh(String refreshToken) {
        Claims claims = keyRing.parse(refreshToken);
        if (!"refresh".equals(claims.get("typ", String.class))) {
            throw new IllegalArgumentException("token type mismatch");
        }
        String uid = claims.getSubject();
        if (uid == null || uid.isBlank()) {
            throw new IllegalArgumentException("missing uid");
        }
        if (isBlocked(uid)) {
            throw new IllegalArgumentException("account deleted or disabled");
        }
        String fid = claims.get("fid", String.class);
        if (fid == null || fid.isBlank()) {
            throw new IllegalArgumentException("missing refresh session family");
        }
        if (Boolean.TRUE.equals(redis.hasKey(PREFIX_REFRESH_REVOKED + fid))) {
            throw new RefreshReuseException("refresh session family revoked");
        }
        String refreshKey = PREFIX_REFRESH + uid;
        String newRefresh = build(uid, refreshTtl, "refresh", fid);
        String expected = sha256(refreshToken) + "|" + fid;
        String replacement = sha256(newRefresh) + "|" + fid;
        Long result = redis.execute(ROTATE_SCRIPT, List.of(refreshKey),
                expected, replacement, String.valueOf(refreshTtl.getSeconds()));
        if (result == null || result == 0L) {
            throw new RefreshReuseException("refresh token revoked or unknown");
        }
        if (result == 2L) {
            String stored = safeGet(refreshKey);
            if (stored != null && stored.endsWith("|" + fid)) {
                revokeFamily(uid, fid);
                throw new RefreshReuseException("refresh token reuse detected; session family revoked");
            }
            revokeFamilyMarker(fid);
            throw new RefreshReuseException("refresh token reuse detected");
        }
        return new Session(uid, issueAccess(uid), newRefresh);
    }

    public void revokeAccess(String token) {
        try {
            Claims claims = keyRing.parse(token);
            String jti = claims.get("jti", String.class);
            if (jti == null) {
                return;
            }
            long remaining = claims.getExpiration().getTime() - System.currentTimeMillis();
            if (remaining > 0) {
                redis.opsForValue().set(PREFIX_REVOKE + jti, "1", Duration.ofMillis(remaining));
            }
        } catch (Exception ignored) {
            // 已过期令牌无需写黑名单
        }
    }

    public void revokeRefresh(String uid) {
        redis.delete(PREFIX_REFRESH + uid);
    }

    public void revokeAllForUser(String uid) {
        revokeRefresh(uid);
        redis.opsForValue().set(PREFIX_USER_DELETED + uid, "1", accessTtl);
    }

    public void revokeAllForDisabled(String uid) {
        revokeRefresh(uid);
        redis.opsForValue().set(PREFIX_USER_DISABLED + uid, "1", accessTtl);
    }

    public void clearDisabled(String uid) {
        redis.delete(PREFIX_USER_DISABLED + uid);
    }

    public void revokeFamily(String uid, String fid) {
        redis.delete(PREFIX_REFRESH + uid);
        revokeFamilyMarker(fid);
        log.warn("refresh token reuse detected; revoked session family uid={}", uid);
    }

    private boolean isBlocked(String uid) {
        return Boolean.TRUE.equals(redis.hasKey(PREFIX_USER_DELETED + uid))
                || Boolean.TRUE.equals(redis.hasKey(PREFIX_USER_DISABLED + uid));
    }

    private void revokeFamilyMarker(String fid) {
        try {
            redis.opsForValue().set(PREFIX_REFRESH_REVOKED + fid, "1", refreshTtl);
        } catch (Exception ignored) {
            // best-effort
        }
    }

    private String safeGet(String key) {
        try {
            return redis.opsForValue().get(key);
        } catch (Exception e) {
            return null;
        }
    }

    private String build(String uid, Duration ttl, String type, String fid) {
        Map<String, Object> claims = new HashMap<>();
        claims.put("typ", type);
        claims.put("uid", uid);
        claims.put("key", consumerKey);
        claims.put("jti", UUID.randomUUID().toString());
        if (fid != null) {
            claims.put("fid", fid);
        }
        return Jwts.builder()
                .subject(uid)
                .claims(claims)
                .header().keyId(keyRing.primaryKid()).and()
                .issuedAt(new Date())
                .expiration(new Date(System.currentTimeMillis() + ttl.toMillis()))
                .signWith(keyRing.primaryKey())
                .compact();
    }

    public record Session(String uid, String accessToken, String refreshToken) {
    }

    public static class RefreshReuseException extends RuntimeException {
        public RefreshReuseException(String message) {
            super(message);
        }
    }

    static String sha256(String input) {
        try {
            byte[] d = MessageDigest.getInstance("SHA-256").digest(input.getBytes(StandardCharsets.UTF_8));
            return HexFormat.of().formatHex(d);
        } catch (Exception e) {
            throw new IllegalStateException("sha256 unavailable", e);
        }
    }
}
