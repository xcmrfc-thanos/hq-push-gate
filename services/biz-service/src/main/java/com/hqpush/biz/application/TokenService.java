package com.hqpush.biz.application;

import io.jsonwebtoken.Claims;
import io.jsonwebtoken.Jwts;
import io.jsonwebtoken.security.Keys;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.script.DefaultRedisScript;
import org.springframework.data.redis.core.script.RedisScript;
import org.springframework.stereotype.Service;

import javax.crypto.SecretKey;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.time.Duration;
import java.util.Date;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.UUID;

/**
 * JWT 签发、校验与吊销（HS256）。
 * claim 契约（docs/11 §7.1）：sub=uid（UUIDv7 字符串）、uid=UUIDv7 字符串、typ=access|refresh、
 * key=consumer-key、jti=UUID；refresh 额外带 fid（会话族）。
 *
 * 吊销策略：
 * - access token：jti 黑名单（Redis key: revoke:access:{jti}，TTL = 剩余有效期）；
 *   账号删除后写 auth:deleted:{uid} 墓碑（TTL = access 有效期），旧 access 立即失效。
 * - refresh token：单次使用轮换（refresh:{uid} = sha256(token)|fid）；
 *   旧 token 再次出现或并发重复使用 → 判定 reuse，吊销整个会话族（DEL refresh:{uid} +
 *   SET refresh:revoked:{fid}），必须重新登录。
 */
@Service
public class TokenService {

    private static final Logger log = LoggerFactory.getLogger(TokenService.class);

    private static final String PREFIX_REVOKE = "revoke:access:";
    private static final String PREFIX_REFRESH = "refresh:";
    private static final String PREFIX_REFRESH_FAMILY = "refresh:fam:";
    private static final String PREFIX_REFRESH_REVOKED = "refresh:revoked:";
    private static final String PREFIX_USER_DELETED = "auth:deleted:";

    /** 原子比较并轮换当前 refresh 哈希；返回 1=成功, 0=无当前会话, 2=不匹配（重用/并发）。 */
    private static final RedisScript<Long> ROTATE_SCRIPT = new DefaultRedisScript<>(
            "local cur = redis.call('GET', KEYS[1]) "
                    + "if not cur then return 0 end "
                    + "if cur == ARGV[1] then "
                    + "  redis.call('SET', KEYS[1], ARGV[2], 'EX', tonumber(ARGV[3])) "
                    + "  return 1 "
                    + "end "
                    + "return 2",
            Long.class);

    private final SecretKey key;
    private final String consumerKey;
    private final Duration accessTtl = Duration.ofHours(2);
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
        return build(uid, accessTtl, "access", null);
    }

    /**
     * 签发 refresh token（新会话族）并写 Redis 白名单（覆盖写，旧 refresh token 立即失效）。
     * 调用方无需再写 Redis，统一在此完成，防止遗漏。
     */
    public String issueRefresh(String uid) {
        String fid = UUID.randomUUID().toString();
        String token = build(uid, refreshTtl, "refresh", fid);
        storeRefresh(uid, token, fid);
        return token;
    }

    /** 校验并返回 uid；type 为期望类型（access/refresh）；access 额外检查 jti 黑名单与账号删除墓碑。 */
    public String verify(String token, String type) {
        Claims claims = parseClaims(token);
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
        if (Boolean.TRUE.equals(redis.hasKey(PREFIX_USER_DELETED + uid))) {
            throw new IllegalArgumentException("account deleted");
        }
        return uid;
    }

    /**
     * 校验 refresh token 并做白名单比对（返回 uid，不轮换）。
     * 保留给只读复核场景；登录态换发请用 {@link #rotateRefresh(String)} 以保证单次使用。
     */
    public String verifyRefresh(String token) {
        Claims claims = parseClaims(token);
        if (!"refresh".equals(claims.get("typ", String.class))) {
            throw new IllegalArgumentException("token type mismatch");
        }
        String uid = claims.getSubject();
        if (uid == null || uid.isBlank()) {
            throw new IllegalArgumentException("missing uid");
        }
        if (Boolean.TRUE.equals(redis.hasKey(PREFIX_USER_DELETED + uid))) {
            throw new IllegalArgumentException("account deleted");
        }
        String stored = redis.opsForValue().get(PREFIX_REFRESH + uid);
        String hash = sha256(token);
        String fid = claims.get("fid", String.class);
        if (stored == null) {
            throw new IllegalArgumentException("refresh token revoked or rotated");
        }
        boolean matches = fid == null ? stored.equals(hash) : stored.equals(hash + "|" + fid);
        if (!matches) {
            throw new RefreshReuseException("refresh token reuse detected");
        }
        return uid;
    }

    /**
     * 单次使用 refresh token 轮换：校验旧 token → 原子替换为新 token（同 fid）→ 返回新 access+refresh。
     * 旧 token 被再次提交（重用/并发竞态）时吊销整个会话族（删除当前 refresh 并记录 revoked 标记）。
     */
    public Session rotateRefresh(String refreshToken) {
        Claims claims = parseClaims(refreshToken);
        if (!"refresh".equals(claims.get("typ", String.class))) {
            throw new IllegalArgumentException("token type mismatch");
        }
        String uid = claims.getSubject();
        if (uid == null || uid.isBlank()) {
            throw new IllegalArgumentException("missing uid");
        }
        if (Boolean.TRUE.equals(redis.hasKey(PREFIX_USER_DELETED + uid))) {
            throw new IllegalArgumentException("account deleted");
        }
        String fid = claims.get("fid", String.class);
        String hash = sha256(refreshToken);
        String refreshKey = PREFIX_REFRESH + uid;

        if (fid == null || fid.isBlank()) {
            // 旧版本无 fid token（仅兼容已存在的单个旧 refresh）：若与当前存储哈希一致则升级为新会话族。
            String stored = redis.opsForValue().get(refreshKey);
            if (stored == null || !stored.equals(hash)) {
                throw new RefreshReuseException("refresh token reuse detected");
            }
            String newFid = UUID.randomUUID().toString();
            String newRefresh = build(uid, refreshTtl, "refresh", newFid);
            storeRefresh(uid, newRefresh, newFid);
            return new Session(uid, issueAccess(uid), newRefresh);
        }

        String newRefresh = build(uid, refreshTtl, "refresh", fid);
        String expected = hash + "|" + fid;
        String replacement = sha256(newRefresh) + "|" + fid;
        Long result = redis.execute(ROTATE_SCRIPT, List.of(refreshKey), expected, replacement,
                String.valueOf(refreshTtl.getSeconds()));
        if (result == null || result == 0L) {
            throw new RefreshReuseException("refresh token revoked or unknown");
        }
        if (result == 2L) {
            // 不匹配：同 fid 说明旧 token 重用或并发轮换，按会话族整体吊销
            String stored = safeGet(refreshKey);
            if (stored != null && stored.endsWith("|" + fid)) {
                revokeFamily(uid, fid);
                throw new RefreshReuseException("refresh token reuse detected; session family revoked");
            }
            revokeFamilyMarker(fid);
            throw new RefreshReuseException("refresh token reuse detected");
        }
        // 成功轮换：刷新族键 TTL 并签发新 access
        try {
            redis.expire(PREFIX_REFRESH_FAMILY + fid, refreshTtl);
        } catch (Exception ignored) {
            // 非安全边界
        }
        return new Session(uid, issueAccess(uid), newRefresh);
    }

    /** 吊销 access token（logout / 改密后调用）；TTL 对齐剩余有效期，不延长。 */
    public void revokeAccess(String token) {
        try {
            Claims claims = parseClaims(token);
            String jti = claims.get("jti", String.class);
            if (jti == null) return;
            long remaining = claims.getExpiration().getTime() - System.currentTimeMillis();
            if (remaining > 0) {
                redis.opsForValue().set(PREFIX_REVOKE + jti, "1", Duration.ofMillis(remaining));
            }
        } catch (Exception ignored) { /* 已过期无需吊销 */ }
    }

    /** 吊销 refresh token（logout / 改密 / 被踢出时调用），同时清理会话族键。 */
    public void revokeRefresh(String uid) {
        String refreshKey = PREFIX_REFRESH + uid;
        String stored = safeGet(refreshKey);
        redis.delete(refreshKey);
        if (stored != null) {
            int bar = stored.lastIndexOf('|');
            if (bar > 0) {
                redis.delete(PREFIX_REFRESH_FAMILY + stored.substring(bar + 1));
            }
        }
    }

    /** 账号注销：吊销 refresh 并写 access 墓碑，已签发 access token 立即失效。 */
    public void revokeAllForUser(String uid) {
        revokeRefresh(uid);
        redis.opsForValue().set(PREFIX_USER_DELETED + uid, "1", accessTtl);
    }

    /** 吊销整个 refresh 会话族（reuse detection）。 */
    public void revokeFamily(String uid, String fid) {
        redis.delete(PREFIX_REFRESH + uid);
        redis.delete(PREFIX_REFRESH_FAMILY + fid);
        revokeFamilyMarker(fid);
        log.warn("refresh token reuse detected; revoked session family (uid={})", uid);
    }

    private void revokeFamilyMarker(String fid) {
        try {
            redis.opsForValue().set(PREFIX_REFRESH_REVOKED + fid, "1", refreshTtl);
        } catch (Exception ignored) {
            // best-effort
        }
    }

    private void storeRefresh(String uid, String token, String fid) {
        String hash = sha256(token);
        redis.opsForValue().set(PREFIX_REFRESH + uid, hash + "|" + fid, refreshTtl);
        redis.opsForValue().set(PREFIX_REFRESH_FAMILY + fid, uid, refreshTtl);
    }

    private String safeGet(String key) {
        try {
            return redis.opsForValue().get(key);
        } catch (Exception e) {
            return null;
        }
    }

    private Claims parseClaims(String token) {
        return Jwts.parser().verifyWith(key).build()
                .parseSignedClaims(token).getPayload();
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
                .issuedAt(new Date())
                .expiration(new Date(System.currentTimeMillis() + ttl.toMillis()))
                .signWith(key)
                .compact();
    }

    /** 登录/换发返回的会话三元组。 */
    public record Session(String uid, String accessToken, String refreshToken) {
    }

    public static class RefreshReuseException extends RuntimeException {
        public RefreshReuseException(String msg) {
            super(msg);
        }
    }

    /** HS256 要求至少 256 位密钥。 */
    private static byte[] pad(byte[] raw, int min) {
        if (raw.length >= min) return raw;
        byte[] out = new byte[min];
        System.arraycopy(raw, 0, out, 0, raw.length);
        for (int i = raw.length; i < min; i++) out[i] = '0';
        return out;
    }

    static String sha256(String input) {
        try {
            MessageDigest md = MessageDigest.getInstance("SHA-256");
            byte[] d = md.digest(input.getBytes(StandardCharsets.UTF_8));
            return java.util.HexFormat.of().formatHex(d);
        } catch (Exception e) {
            throw new IllegalStateException(e);
        }
    }
}
