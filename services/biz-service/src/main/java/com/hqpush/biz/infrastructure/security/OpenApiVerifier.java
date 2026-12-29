package com.hqpush.biz.infrastructure.security;

import com.hqpush.biz.application.exception.OpenApiException;
import com.hqpush.biz.domain.DeveloperConfig;
import com.hqpush.biz.infrastructure.persistence.DeveloperMapper;
import com.hqpush.biz.infrastructure.persistence.UsageMapper;
import com.hqpush.biz.infrastructure.redis.RedisAtomicCounter;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Component;

import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.time.Duration;
import java.util.Arrays;
import java.util.Comparator;

/**
 * 开放平台 AK/SK 请求鉴权器（时间窗 ±300s、RFC3986 规范化查询串、HMAC-SHA256 恒时比签与 Nonce 防重放）。
 *
 * <p>严格 fail-closed：仅接受 {@link SecretBox} 加密后的 {@code v1:} 形态 {@code app_secret}。</p>
 */
@Component
public class OpenApiVerifier {

    public static final long TS_WINDOW_MS = 300_000;
    public static final long NONCE_TTL_SECONDS = 600;

    private final DeveloperMapper devs;
    private final StringRedisTemplate redis;
    private final UsageMapper usage;
    private final SecretBox secretBox;
    private final long rateLimitPerMin;

    public OpenApiVerifier(DeveloperMapper devs, StringRedisTemplate redis,
                           UsageMapper usage, SecretBox secretBox) {
        this.devs = devs;
        this.redis = redis;
        this.usage = usage;
        this.secretBox = secretBox;
        this.rateLimitPerMin = parseRateLimit();
    }

    private static long parseRateLimit() {
        try {
            String v = System.getenv("HQ_OPEN_RATE_LIMIT");
            if (v != null && !v.isBlank()) {
                return Long.parseLong(v.trim());
            }
        } catch (NumberFormatException ignored) {
            // 使用默认值
        }
        return 600L;
    }

    /** 构造签名原串（客户端与服务端严格同构）。 */
    public static String stringToSign(String method, String path, String canonicalQuery,
                                      String ts, String nonce, String body) {
        return String.join("\n",
                method.toUpperCase(), path, canonicalQuery == null ? "" : canonicalQuery,
                ts, nonce, SecretBox.sha256Hex(body == null ? new byte[0] : body.getBytes(StandardCharsets.UTF_8)));
    }

    /** RFC3986 规范化查询串：解码后重新按 RFC3986 百分号编码（空格为 {@code %20}），按 (key, value) 字典序拼接。 */
    public static String canonicalQuery(String rawQuery) {
        if (rawQuery == null || rawQuery.isBlank()) {
            return "";
        }
        return Arrays.stream(rawQuery.split("&"))
                .filter(p -> !p.isBlank())
                .map(p -> {
                    int eq = p.indexOf('=');
                    String rawKey = eq < 0 ? p : p.substring(0, eq);
                    String rawVal = eq < 0 ? "" : p.substring(eq + 1);
                    return new String[]{
                            rfc3986Encode(decodeQueryComponent(rawKey)),
                            rfc3986Encode(decodeQueryComponent(rawVal))
                    };
                })
                .sorted(Comparator.comparing((String[] a) -> a[0]).thenComparing(a -> a[1]))
                .map(kv -> kv[0] + "=" + kv[1])
                .reduce((a, b) -> a + "&" + b)
                .orElse("");
    }

    /** 完整校验入口；通过返回开发者配置，失败抛出带业务码与 HTTP 状态码的 {@link OpenApiException}。 */
    public DeveloperConfig verify(String method, String path, String rawQuery, String body,
                                  String accessKey, String ts, String nonce, String signature) {
        if (accessKey == null || accessKey.isBlank() || ts == null || nonce == null || signature == null) {
            throw new OpenApiException(40104, 401, "missing auth headers");
        }
        String ak = accessKey.trim();
        String nonceTrim = nonce.trim();
        String tsTrim = ts.trim();
        String sigTrim = signature.trim();
        if (ak.isEmpty() || ak.length() > 64 || nonceTrim.isEmpty() || nonceTrim.length() > 64
                || tsTrim.isEmpty() || tsTrim.length() > 32 || sigTrim.isEmpty() || sigTrim.length() > 256) {
            throw new OpenApiException(40104, 401, "invalid auth parameters");
        }
        DeveloperConfig dev = devs.findByAccessKey(ak);
        if (dev == null) {
            throw new OpenApiException(40104, 401, "unknown access key");
        }
        long tsMs;
        try {
            tsMs = Long.parseLong(tsTrim);
        } catch (NumberFormatException e) {
            throw new OpenApiException(40105, 401, "bad timestamp");
        }
        if (Math.abs(System.currentTimeMillis() - tsMs) > TS_WINDOW_MS) {
            throw new OpenApiException(40105, 401, "timestamp out of window");
        }

        String storedSecret = dev.getAppSecret();
        if (storedSecret == null || !storedSecret.startsWith(SecretBox.PREFIX)) {
            throw new OpenApiException(50311, 503, "invalid stored app_secret format");
        }
        String appSecret;
        try {
            appSecret = secretBox.decrypt(storedSecret);
        } catch (Exception e) {
            throw new OpenApiException(50311, 503, "app_secret decrypt failed");
        }

        String expected = hmacSha256Hex(appSecret,
                stringToSign(method, path, canonicalQuery(rawQuery), tsTrim, nonceTrim, body == null ? "" : body));
        if (!signatureEquals(expected, sigTrim)) {
            throw new OpenApiException(40104, 401, "signature mismatch");
        }
        rateLimit(ak);
        String nonceKey = "open:nonce:" + ak + ":" + nonceTrim;
        Boolean first = redis.opsForValue().setIfAbsent(nonceKey, "1", Duration.ofSeconds(NONCE_TTL_SECONDS));
        if (!Boolean.TRUE.equals(first)) {
            throw new OpenApiException(40106, 401, "nonce replayed");
        }
        return dev;
    }

    private void rateLimit(String accessKey) {
        String window = String.valueOf(System.currentTimeMillis() / 60_000);
        String key = "open:rl:" + accessKey + ":" + window;
        Long n = RedisAtomicCounter.incrWithTtl(redis, key, 60);
        if (n != null && n > rateLimitPerMin) {
            throw new OpenApiException(42901, 429, "rate limit exceeded", 60);
        }
    }

    public void recordUsage(String accessKey, String path, int statusCode, long latencyMs) {
        try {
            usage.insert(accessKey, path, statusCode, (int) Math.min(latencyMs, Integer.MAX_VALUE));
        } catch (Exception ignored) {
            // 计量失败不阻塞主请求
        }
    }

    private static String decodeQueryComponent(String s) {
        try {
            return URLDecoder.decode(s, StandardCharsets.UTF_8);
        } catch (IllegalArgumentException e) {
            return s;
        }
    }

    /** RFC3986 百分号编码：仅保留非保留字符 {@code A-Za-z0-9-_.~}，其余字节转为大写 {@code %XX}。 */
    public static String rfc3986Encode(String s) {
        byte[] bytes = s.getBytes(StandardCharsets.UTF_8);
        StringBuilder sb = new StringBuilder(bytes.length);
        for (byte b : bytes) {
            int c = b & 0xFF;
            if ((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
                    || c == '-' || c == '_' || c == '.' || c == '~') {
                sb.append((char) c);
            } else {
                sb.append('%')
                        .append(Character.toUpperCase(Character.forDigit((c >> 4) & 0xF, 16)))
                        .append(Character.toUpperCase(Character.forDigit(c & 0xF, 16)));
            }
        }
        return sb.toString();
    }

    private static String hmacSha256Hex(String secret, String data) {
        try {
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(secret.getBytes(StandardCharsets.UTF_8), "HmacSHA256"));
            byte[] d = mac.doFinal(data.getBytes(StandardCharsets.UTF_8));
            StringBuilder sb = new StringBuilder(d.length * 2);
            for (byte b : d) {
                sb.append(Character.forDigit((b >> 4) & 0xF, 16))
                        .append(Character.forDigit(b & 0xF, 16));
            }
            return sb.toString();
        } catch (Exception e) {
            throw new IllegalStateException("hmac unavailable", e);
        }
    }

    private static boolean signatureEquals(String a, String b) {
        return MessageDigest.isEqual(a.getBytes(StandardCharsets.UTF_8), b.getBytes(StandardCharsets.UTF_8));
    }
}
