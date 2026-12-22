package com.hqpush.biz.application;

import com.hqpush.biz.domain.DeveloperConfig;
import com.hqpush.biz.domain.DeveloperMapper;
import com.hqpush.biz.domain.UsageMapper;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Component;

import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.Comparator;

/** 开放面 AK/SK 鉴权（docs/11 §5：Timestamp ±300s + Nonce 防重放 + HMAC-SHA256 恒时比较）。
 *  StringToSign = METHOD \n PATH \n CANONICAL_QUERY \n TS \n NONCE \n SHA256_HEX(BODY)
 *  X-Signature  = HEX(HMAC-SHA256(app_secret, StringToSign))
 *  校验顺序：ak 存在 → 时间窗 → 恒时比签 → per-AK 限流 → nonce（Redis SETNX 600s）。app_secret 兼容 v1: 密文。 */
@Component
public class OpenApiVerifier {

    static final long TS_WINDOW_MS = 300_000;
    /** Nonce TTL 必须 >= 2 * TS_WINDOW_MS，覆盖整个时间窗防重放。 */
    public static final long NONCE_TTL_SECONDS = 600;
    private final DeveloperMapper devs;
    private final StringRedisTemplate redis;
    private final UsageMapper usage;
    private final long rateLimitPerMin;

    public OpenApiVerifier(DeveloperMapper devs, StringRedisTemplate redis, UsageMapper usage) {
        this.devs = devs;
        this.redis = redis;
        this.usage = usage;
        long limit = 600;
        try {
            String v = System.getenv("HQ_OPEN_RATE_LIMIT");
            if (v != null && !v.isBlank()) {
                limit = Long.parseLong(v.trim());
            }
        } catch (NumberFormatException ignored) {
            // 保持默认 600/min
        }
        this.rateLimitPerMin = limit;
    }

    /** 纯函数：签名串（客户端与服务端同构实现）。 */
    public static String stringToSign(String method, String path, String canonicalQuery,
                                      String ts, String nonce, String body) {
        return String.join("\n",
                method.toUpperCase(), path, canonicalQuery == null ? "" : canonicalQuery,
                ts, nonce, SecretBox.sha256Hex(body == null ? new byte[0] : body.getBytes(StandardCharsets.UTF_8)));
    }

    /** query 串规范化：参数按名字典序、值 RFC3986 风格编码（空格 %20）后 k=v& 拼接。 */
    public static String canonicalQuery(String rawQuery) {
        if (rawQuery == null || rawQuery.isBlank()) {
            return "";
        }
        return Arrays.stream(rawQuery.split("&"))
                .filter(p -> !p.isBlank())
                .map(p -> {
                    int eq = p.indexOf('=');
                    String k = eq < 0 ? p : p.substring(0, eq);
                    String v = eq < 0 ? "" : p.substring(eq + 1);
                    return new String[]{k, v};
                })
                .sorted(Comparator.comparing(a -> a[0]))
                .map(kv -> kv[0] + "=" + kv[1])
                .reduce((a, b) -> a + "&" + b)
                .orElse("");
    }

    /** 完整校验；通过返回开发者配置，失败抛 OpenApiException（code 对齐 docs/11 §3）。 */
    public DeveloperConfig verify(String method, String path, String rawQuery, String body,
                                  String accessKey, String ts, String nonce, String signature) {
        if (accessKey == null || accessKey.isBlank() || ts == null || nonce == null || signature == null) {
            throw new OpenApiException(40104, 401, "missing auth headers");
        }
        String ak = accessKey.trim();
        String nonceTrim = nonce.trim();
        String tsTrim = ts.trim();
        String sigTrim = signature.trim();
        // 参数/nonce 长度上限先于 Redis 访问（防未鉴权大参数撑爆内存与键空间）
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

        String appSecret = dev.getAppSecret();
        if (appSecret.startsWith(SecretBox_PREFIX)) {
            appSecret = SecretBox.decrypt(appSecret); // v1: 密文（HQ_MASTER_KEYS 已配）
        }
        String expected = hmacSha256Hex(appSecret,
                stringToSign(method, path, canonicalQuery(rawQuery), tsTrim, nonceTrim, body == null ? "" : body));
        if (!signatureEquals(expected, sigTrim)) {
            throw new OpenApiException(40104, 401, "signature mismatch");
        }
        // 限流移到 AK 存在 + 签名验证通过之后，避免攻击者伪造 AK/签名耗尽任意账号配额
        rateLimit(ak);
        // 验签通过后才写 nonce（TTL 600s >= 2 * TS_WINDOW_MS；防未鉴权请求刷爆 Redis）
        String nonceKey = "open:nonce:" + ak + ":" + nonceTrim;
        Boolean first = redis.opsForValue().setIfAbsent(nonceKey, "1",
                java.time.Duration.ofSeconds(NONCE_TTL_SECONDS));
        if (!Boolean.TRUE.equals(first)) {
            throw new OpenApiException(40106, 401, "nonce replayed");
        }
        return dev;
    }

    /** per-AK 分钟级限流（Redis 原子 Lua INCR+EXPIRE 60s 窗口；docs/12 B18 per-developer 限流）。 */
    private void rateLimit(String accessKey) {
        String window = String.valueOf(System.currentTimeMillis() / 60_000);
        String key = "open:rl:" + accessKey + ":" + window;
        Long n = RedisAtomicCounter.incrWithTtl(redis, key, 60);
        if (n != null && n > rateLimitPerMin) {
            throw new OpenApiException(42901, 429, "rate limit exceeded", 60); // 60s 滑窗配额
        }
    }

    public void recordUsage(String accessKey, String path, int statusCode, long latencyMs) {
        try {
            usage.insert(accessKey, path, statusCode, (int) Math.min(latencyMs, Integer.MAX_VALUE));
        } catch (Exception ignored) {
            // 计量失败不阻塞主请求（U1 口径；U3 计费切换前补补偿队列）
        }
    }

    static final String SecretBox_PREFIX = "v1:";

    private static String hmacSha256Hex(String secret, String data) {
        try {
            javax.crypto.Mac mac = javax.crypto.Mac.getInstance("HmacSHA256");
            mac.init(new javax.crypto.spec.SecretKeySpec(secret.getBytes(StandardCharsets.UTF_8), "HmacSHA256"));
            return bytesToHex(mac.doFinal(data.getBytes(StandardCharsets.UTF_8)));
        } catch (Exception e) {
            throw new IllegalStateException(e);
        }
    }

    private static String bytesToHex(byte[] d) {
        StringBuilder sb = new StringBuilder(d.length * 2);
        for (byte b : d) {
            sb.append(Character.forDigit((b >> 4) & 0xF, 16)).append(Character.forDigit(b & 0xF, 16));
        }
        return sb.toString();
    }

    private static boolean signatureEquals(String a, String b) {
        return java.security.MessageDigest.isEqual(
                a.getBytes(StandardCharsets.UTF_8), b.getBytes(StandardCharsets.UTF_8));
    }
}
