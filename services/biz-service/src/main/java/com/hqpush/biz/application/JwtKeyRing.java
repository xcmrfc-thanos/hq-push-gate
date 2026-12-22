package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import io.jsonwebtoken.Claims;
import io.jsonwebtoken.JwtException;
import io.jsonwebtoken.Jwts;
import io.jsonwebtoken.security.Keys;

import javax.crypto.SecretKey;
import java.nio.charset.StandardCharsets;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.Map;

/**
 * JWT 密钥环（HS256，kid 轮换）：
 * - 配置来源：HQ_JWT_KEYS="k2=<secret>,k1=<old secret>"（首个=签发/新钥，其余仅验签平滑期），
 *   或兼容单钥 HQ_JWT_SECRET + HQ_JWT_KEY_ID（默认 k1）加 HQ_JWT_SECRET_PREVIOUS + previous-key-id（默认 k0）。
 * - 签发：始终使用密钥环首个 KID，在 JWS header 写入 kid。
 * - 验签：按 JWS header 的 kid 选钥；无 kid 的历史 token 依次尝试环内所有密钥（滚动升级平滑期），
 *   未知 kid 或全部验签失败拒绝。
 * - prod 门禁：禁止空密钥/dev 默认值/短于 32 字节的弱密钥。
 */
public final class JwtKeyRing {

    private static final String DEV_DEFAULT = "dev-jwt-secret";
    public static final String DEFAULT_KEY_ID = "k1";
    public static final String DEFAULT_PREVIOUS_KEY_ID = "k0";

    private final Map<String, SecretKey> keys = new LinkedHashMap<>();
    private final ObjectMapper om;

    /** 兼容旧 6 参构造（无容器 ObjectMapper 注入时使用默认实例）。 */
    public JwtKeyRing(String keysSpec, String secret, String keyId,
                      String previousSecret, String previousKeyId, String profile) {
        this(keysSpec, secret, keyId, previousSecret, previousKeyId, profile, new ObjectMapper());
    }

    public JwtKeyRing(String keysSpec, String secret, String keyId,
                      String previousSecret, String previousKeyId, String profile,
                      ObjectMapper objectMapper) {
        this.om = objectMapper == null ? new ObjectMapper() : objectMapper;
        Map<String, String> raw = new LinkedHashMap<>();
        if (keysSpec != null && !keysSpec.isBlank()) {
            for (String part : keysSpec.split(",")) {
                String p = part.trim();
                if (p.isEmpty()) {
                    continue;
                }
                int eq = p.indexOf('=');
                if (eq <= 0 || eq == p.length() - 1) {
                    throw new IllegalStateException("HQ_JWT_KEYS entry must be kid=secret");
                }
                raw.put(p.substring(0, eq).trim(), p.substring(eq + 1).trim());
            }
            if (raw.isEmpty()) {
                throw new IllegalStateException("HQ_JWT_KEYS has no usable key");
            }
        } else {
            String cur = secret == null ? "" : secret.trim();
            if (cur.isEmpty()) {
                throw new IllegalStateException("hq.jwt.secret is required");
            }
            String kid = keyId == null || keyId.isBlank() ? DEFAULT_KEY_ID : keyId.trim();
            raw.put(kid, cur);
            if (previousSecret != null && !previousSecret.isBlank()) {
                String prevKid = previousKeyId == null || previousKeyId.isBlank()
                        ? DEFAULT_PREVIOUS_KEY_ID : previousKeyId.trim();
                if (prevKid.equals(kid)) {
                    throw new IllegalStateException("jwt previous key id must differ from current key id");
                }
                raw.put(prevKid, previousSecret.trim());
            }
        }
        boolean prod = "prod".equals(profile);
        for (Map.Entry<String, String> e : raw.entrySet()) {
            String kid = e.getKey();
            String s = e.getValue();
            if (kid == null || kid.isBlank()) {
                throw new IllegalStateException("jwt kid must not be blank");
            }
            if (s == null || s.isBlank()) {
                throw new IllegalStateException("jwt key " + kid + " is blank");
            }
            if (prod && (DEV_DEFAULT.equals(s) || s.getBytes(StandardCharsets.UTF_8).length < 32)) {
                throw new IllegalStateException(
                        "hq.profile=prod 要求注入长度>=32字节的强 JWT 密钥（禁止 dev 默认值，kid=" + kid + "）");
            }
            keys.put(kid, Keys.hmacShaKeyFor(pad(s.getBytes(StandardCharsets.UTF_8), 32)));
        }
    }

    public String primaryKid() {
        return keys.keySet().iterator().next();
    }

    public SecretKey primaryKey() {
        return keys.values().iterator().next();
    }

    /** 按 kid 选择钥匙验签；无 kid 的存量 token 兼容遍历全部钥匙。 */
    public Claims parse(String token) {
        String kid = extractKid(token);
        if (kid != null && !kid.isBlank()) {
            SecretKey key = keys.get(kid);
            if (key == null) {
                throw new IllegalArgumentException("unknown jwt kid: " + kid);
            }
            return parseWith(key, token);
        }
        JwtException last = null;
        for (SecretKey key : keys.values()) {
            try {
                return parseWith(key, token);
            } catch (JwtException e) {
                last = e;
            }
        }
        throw new IllegalArgumentException("invalid jwt signature", last);
    }

    private static Claims parseWith(SecretKey key, String token) {
        return Jwts.parser().verifyWith(key).build().parseSignedClaims(token).getPayload();
    }

    private String extractKid(String token) {
        try {
            String[] parts = token.split("\\.");
            if (parts.length < 2) {
                return null;
            }
            byte[] header = Base64.getUrlDecoder().decode(parts[0]);
            JsonNode node = om.readTree(header);
            JsonNode kid = node.get("kid");
            return kid == null || kid.isNull() ? null : kid.asText();
        } catch (Exception e) {
            return null;
        }
    }

    static byte[] pad(byte[] raw, int min) {
        if (raw.length >= min) return raw;
        byte[] out = new byte[min];
        System.arraycopy(raw, 0, out, 0, raw.length);
        for (int i = raw.length; i < min; i++) out[i] = '0';
        return out;
    }
}
