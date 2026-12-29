package com.hqpush.biz.infrastructure.security;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import io.jsonwebtoken.Claims;
import io.jsonwebtoken.JwtParser;
import io.jsonwebtoken.Jwts;
import io.jsonwebtoken.security.Keys;

import javax.crypto.SecretKey;
import java.nio.charset.StandardCharsets;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Objects;

/**
 * JWT 密钥环（HS256，强制 JWS Header 携带 {@code kid}，禁止无 {@code kid} 暴力轮询）。
 *
 * <p>生产环境下拒绝空密钥、默认开发密钥或短于 32 字节的弱密钥。</p>
 */
public final class JwtKeyRing {

    private static final String DEV_DEFAULT = "dev-jwt-secret";
    public static final String DEFAULT_KEY_ID = "k1";
    public static final String DEFAULT_PREVIOUS_KEY_ID = "k0";

    private final Map<String, SecretKey> keys = new LinkedHashMap<>();
    private final Map<String, JwtParser> parsers = new LinkedHashMap<>();
    private final ObjectMapper objectMapper;

    public JwtKeyRing(String keysSpec, String secret, String keyId,
                      String previousSecret, String previousKeyId, String profile,
                      ObjectMapper objectMapper) {
        this.objectMapper = Objects.requireNonNull(objectMapper, "objectMapper");
        Map<String, String> raw = parseConfig(keysSpec, secret, keyId, previousSecret, previousKeyId);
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
                        "prod requires strong JWT secret >= 32 bytes (kid=" + kid + ")");
            }
            SecretKey key = Keys.hmacShaKeyFor(pad(s.getBytes(StandardCharsets.UTF_8), 32));
            keys.put(kid, key);
            parsers.put(kid, Jwts.parser().verifyWith(key).build());
        }
    }

    private static Map<String, String> parseConfig(String keysSpec, String secret, String keyId,
                                                   String previousSecret, String previousKeyId) {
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
            return raw;
        }
        String cur = secret == null ? "" : secret.trim();
        if (cur.isEmpty()) {
            throw new IllegalStateException("hq.jwt.secret is required");
        }
        String kid = (keyId == null || keyId.isBlank()) ? DEFAULT_KEY_ID : keyId.trim();
        raw.put(kid, cur);
        if (previousSecret != null && !previousSecret.isBlank()) {
            String prevKid = (previousKeyId == null || previousKeyId.isBlank())
                    ? DEFAULT_PREVIOUS_KEY_ID : previousKeyId.trim();
            if (prevKid.equals(kid)) {
                throw new IllegalStateException("jwt previous key id must differ from current key id");
            }
            raw.put(prevKid, previousSecret.trim());
        }
        return raw;
    }

    public String primaryKid() {
        return keys.keySet().iterator().next();
    }

    public SecretKey primaryKey() {
        return keys.values().iterator().next();
    }

    /** 强制按 JWS Header 中的 {@code kid} 精确定位预构建 {@link JwtParser} 验签；缺失或未知 {@code kid} 直接拒绝。 */
    public Claims parse(String token) {
        String kid = extractKid(token);
        if (kid == null || kid.isBlank()) {
            throw new IllegalArgumentException("missing jwt kid");
        }
        JwtParser parser = parsers.get(kid);
        if (parser == null) {
            throw new IllegalArgumentException("unknown jwt kid: " + kid);
        }
        return parser.parseSignedClaims(token).getPayload();
    }

    private String extractKid(String token) {
        if (token == null || token.isBlank()) {
            return null;
        }
        try {
            String[] parts = token.split("\\.");
            if (parts.length != 3) {
                return null;
            }
            byte[] header = Base64.getUrlDecoder().decode(parts[0]);
            JsonNode node = objectMapper.readTree(header);
            JsonNode kid = node.get("kid");
            return kid == null || kid.isNull() ? null : kid.asText();
        } catch (Exception e) {
            return null;
        }
    }

    static byte[] pad(byte[] raw, int min) {
        if (raw.length >= min) {
            return raw;
        }
        byte[] out = new byte[min];
        System.arraycopy(raw, 0, out, 0, raw.length);
        for (int i = raw.length; i < min; i++) {
            out[i] = '0';
        }
        return out;
    }
}
