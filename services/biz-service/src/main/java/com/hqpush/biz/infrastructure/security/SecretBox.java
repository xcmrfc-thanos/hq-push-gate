package com.hqpush.biz.infrastructure.security;

import com.hqpush.biz.application.exception.SecretStorageUnavailableException;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Component;

import javax.crypto.Cipher;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.SecretKeySpec;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.util.Base64;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;

/**
 * 凭据对称加解密组件（AES-256-GCM，格式 {@code v1:<kid>:<base64url(nonce||ct||tag)>}，AAD 绑定 {@code kid}）。
 *
 * <p>启动时从 {@code HQ_MASTER_KEYS}（{@code k1=<hex64>[,k0=<hex64>...]}）一次性解析并缓存只读密钥环，
 * 不再回退旧单键变量，且所有加解密路径严格 fail-closed 仅接受 {@code v1:} 密文。</p>
 */
@Component
public class SecretBox {

    public static final String PREFIX = "v1:";
    private static final String VERSION = "v1";
    private static final int NONCE_LEN = 12;
    private static final int TAG_BITS = 128;
    private static final SecureRandom RNG = new SecureRandom();

    private final Map<String, byte[]> keyRing;
    private final String primaryKid;
    private final byte[] primaryKey;
    private final String configError;

    @Autowired
    public SecretBox(@Value("${hq.master-keys:}") String configuredKeys) {
        String raw = (configuredKeys != null && !configuredKeys.isBlank())
                ? configuredKeys.trim()
                : readEnvKeys();
        if (raw.isBlank()) {
            this.keyRing = Collections.emptyMap();
            this.primaryKid = null;
            this.primaryKey = null;
            this.configError = "HQ_MASTER_KEYS not configured";
            return;
        }
        Map<String, byte[]> parsed = parseKeyRing(raw);
        this.keyRing = Collections.unmodifiableMap(parsed);
        Map.Entry<String, byte[]> first = this.keyRing.entrySet().iterator().next();
        this.primaryKid = first.getKey();
        this.primaryKey = first.getValue();
        this.configError = null;
    }

    /** 解析并校验主密钥环字符串（{@code kid=hex64[,kid2=hex64...]}）。 */
    public static Map<String, byte[]> parseKeyRing(String raw) {
        if (raw == null || raw.isBlank()) {
            throw new IllegalStateException("HQ_MASTER_KEYS not configured");
        }
        Map<String, byte[]> keys = new LinkedHashMap<>();
        for (String part : raw.split(",")) {
            String p = part.trim();
            if (p.isEmpty()) {
                continue;
            }
            int eq = p.indexOf('=');
            if (eq <= 0 || eq == p.length() - 1) {
                throw new IllegalStateException("HQ_MASTER_KEYS entry must be kid=hex64");
            }
            String kid = p.substring(0, eq).trim();
            String hex = p.substring(eq + 1).trim();
            if (kid.isEmpty()) {
                throw new IllegalStateException("master key kid must not be blank");
            }
            byte[] key = hexDecode(hex);
            if (key.length != 32) {
                throw new IllegalStateException("master key " + kid + " must be 32-byte hex64");
            }
            keys.putIfAbsent(kid, key);
        }
        if (keys.isEmpty()) {
            throw new IllegalStateException("HQ_MASTER_KEYS has no usable key");
        }
        return keys;
    }

    /** 生产启动门禁校验：未配置主密钥环时快速失败。 */
    public void requireConfigured() {
        if (!isConfigured()) {
            throw new IllegalStateException("HQ_MASTER_KEYS is required in prod: " + configError);
        }
    }

    public boolean isConfigured() {
        return primaryKey != null && primaryKid != null;
    }

    /** 使用当前主密钥加密明文，输出 {@code v1:<kid>:<base64url>}；未配置密钥环时 fail-closed。 */
    public String encrypt(String plaintext) {
        if (!isConfigured()) {
            throw new SecretStorageUnavailableException("HQ_MASTER_KEYS not configured");
        }
        return encryptWith(plaintext, primaryKid, primaryKey);
    }

    /** 仅接受 {@code v1:} 密文并按 {@code kid} 解密；非 {@code v1:} 或校验失败一律拒绝。 */
    public String decrypt(String token) {
        if (token == null || !token.startsWith(PREFIX)) {
            throw new IllegalArgumentException("ciphertext must use v1: format");
        }
        if (!isConfigured()) {
            throw new SecretStorageUnavailableException("HQ_MASTER_KEYS not configured");
        }
        String[] parts = token.split(":", 3);
        if (parts.length != 3 || !VERSION.equals(parts[0]) || parts[1].isEmpty() || parts[2].isEmpty()) {
            throw new IllegalArgumentException("invalid v1 ciphertext format");
        }
        byte[] key = keyRing.get(parts[1]);
        if (key == null) {
            throw new IllegalArgumentException("unknown master key kid: " + parts[1]);
        }
        return decryptWith(parts[1], parts[2], key);
    }

    public static String encryptWith(String plaintext, String kid, byte[] key) {
        try {
            byte[] nonce = new byte[NONCE_LEN];
            RNG.nextBytes(nonce);
            Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
            c.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(key, "AES"), new GCMParameterSpec(TAG_BITS, nonce));
            c.updateAAD(kid.getBytes(StandardCharsets.UTF_8));
            byte[] ct = c.doFinal(plaintext.getBytes(StandardCharsets.UTF_8));
            byte[] blob = new byte[nonce.length + ct.length];
            System.arraycopy(nonce, 0, blob, 0, nonce.length);
            System.arraycopy(ct, 0, blob, nonce.length, ct.length);
            return VERSION + ":" + kid + ":" + Base64.getUrlEncoder().withoutPadding().encodeToString(blob);
        } catch (Exception e) {
            throw new IllegalStateException("secretbox encrypt failed", e);
        }
    }

    private static String decryptWith(String kid, String encodedBlob, byte[] key) {
        try {
            byte[] blob = Base64.getUrlDecoder().decode(encodedBlob);
            if (blob.length <= NONCE_LEN) {
                throw new IllegalArgumentException("ciphertext too short");
            }
            Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
            c.init(Cipher.DECRYPT_MODE, new SecretKeySpec(key, "AES"),
                    new GCMParameterSpec(TAG_BITS, blob, 0, NONCE_LEN));
            c.updateAAD(kid.getBytes(StandardCharsets.UTF_8));
            byte[] pt = c.doFinal(blob, NONCE_LEN, blob.length - NONCE_LEN);
            return new String(pt, StandardCharsets.UTF_8);
        } catch (IllegalArgumentException e) {
            throw e;
        } catch (Exception e) {
            throw new IllegalArgumentException("secretbox decrypt failed");
        }
    }

    /** 敏感串脱敏（保留前 3 后 4，其余掩码）。 */
    public static String mask(String s) {
        if (s == null || s.length() <= 8) {
            return "***";
        }
        return s.substring(0, 3) + "***" + s.substring(s.length() - 4);
    }

    /** 计算字节数组的小写十六进制 SHA-256 摘要。 */
    public static String sha256Hex(byte[] data) {
        try {
            byte[] d = MessageDigest.getInstance("SHA-256").digest(data);
            StringBuilder sb = new StringBuilder(d.length * 2);
            for (byte b : d) {
                sb.append(Character.forDigit((b >> 4) & 0xF, 16))
                        .append(Character.forDigit(b & 0xF, 16));
            }
            return sb.toString();
        } catch (Exception e) {
            throw new IllegalStateException("sha256 unavailable", e);
        }
    }

    private static String readEnvKeys() {
        String v = System.getenv("HQ_MASTER_KEYS");
        return v == null ? "" : v.trim();
    }

    private static byte[] hexDecode(String s) {
        if (s.length() % 2 != 0) {
            throw new IllegalStateException("odd hex length");
        }
        byte[] out = new byte[s.length() / 2];
        for (int i = 0; i < out.length; i++) {
            out[i] = (byte) Integer.parseInt(s.substring(i * 2, i * 2 + 2), 16);
        }
        return out;
    }
}
