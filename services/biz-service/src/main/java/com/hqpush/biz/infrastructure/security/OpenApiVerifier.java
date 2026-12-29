package com.hqpush.biz.infrastructure.security;

import com.hqpush.biz.application.exception.OpenApiException;
import com.hqpush.biz.domain.DeveloperConfig;
import com.hqpush.biz.infrastructure.persistence.DeveloperMapper;
import com.hqpush.biz.infrastructure.persistence.UsageMapper;
import com.hqpush.biz.infrastructure.redis.RedisAtomicCounter;
import jakarta.annotation.PreDestroy;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Component;

import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Comparator;
import java.util.List;
import java.util.concurrent.ArrayBlockingQueue;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;

/**
 * 开放平台 AK/SK 请求鉴权器（时间窗 ±300s、RFC3986 规范化查询串、HMAC-SHA256 恒时比签与 Nonce 防重放）。
 *
 * <p>严格 fail-closed：仅接受 {@link SecretBox} 加密后的 {@code v1:} 形态 {@code app_secret}；
 * 开发者配置使用 30 秒进程内缓存（轮换/改推送模式时失效），调用计量经有界队列异步批量落库并在停机时排空。</p>
 */
@Component
public class OpenApiVerifier {

    private static final Logger log = LoggerFactory.getLogger(OpenApiVerifier.class);

    public static final long TS_WINDOW_MS = 300_000;
    public static final long NONCE_TTL_SECONDS = 600;
    private static final long DEV_CACHE_TTL_NS = TimeUnit.SECONDS.toNanos(30);
    private static final int MAX_DEV_CACHE_SIZE = 2048;
    private static final int USAGE_QUEUE_CAPACITY = 4096;
    private static final int USAGE_BATCH_SIZE = 100;

    private record CachedDev(DeveloperConfig config, long expiresAtNs) {
    }

    private final DeveloperMapper devs;
    private final StringRedisTemplate redis;
    private final UsageMapper usage;
    private final SecretBox secretBox;
    private final long rateLimitPerMin;
    private final ConcurrentHashMap<String, CachedDev> devCache = new ConcurrentHashMap<>();
    private final ArrayBlockingQueue<UsageMapper.UsageEntry> usageQueue =
            new ArrayBlockingQueue<>(USAGE_QUEUE_CAPACITY);
    private final ScheduledExecutorService usageFlusher;

    public OpenApiVerifier(DeveloperMapper devs, StringRedisTemplate redis,
                           UsageMapper usage, SecretBox secretBox) {
        this.devs = devs;
        this.redis = redis;
        this.usage = usage;
        this.secretBox = secretBox;
        this.rateLimitPerMin = parseRateLimit();
        this.usageFlusher = Executors.newSingleThreadScheduledExecutor(r -> {
            Thread t = new Thread(r, "open-usage-flusher");
            t.setDaemon(true);
            return t;
        });
        this.usageFlusher.scheduleWithFixedDelay(this::flushUsageQueue, 1, 1, TimeUnit.SECONDS);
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

    /** 失效指定 AccessKey 的开发者配置缓存（密钥轮换或推送模式变更后调用）。 */
    public void invalidateDeveloperCache(String accessKey) {
        if (accessKey != null && !accessKey.isBlank()) {
            devCache.remove(accessKey.trim());
        }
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
        DeveloperConfig dev = loadDeveloper(ak);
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

    private DeveloperConfig loadDeveloper(String ak) {
        long nowNs = System.nanoTime();
        CachedDev cached = devCache.get(ak);
        if (cached != null && nowNs < cached.expiresAtNs()) {
            return cached.config();
        }
        DeveloperConfig dev = devs.findByAccessKey(ak);
        if (dev == null) {
            devCache.remove(ak);
            return null;
        }
        if (devCache.size() > MAX_DEV_CACHE_SIZE) {
            devCache.entrySet().removeIf(e -> nowNs >= e.getValue().expiresAtNs());
            if (devCache.size() > MAX_DEV_CACHE_SIZE) {
                devCache.clear();
            }
        }
        devCache.put(ak, new CachedDev(dev, nowNs + DEV_CACHE_TTL_NS));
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

    /** 异步入队调用计量（满队时非阻塞丢弃，不拖慢开放接口响应）。 */
    public void recordUsage(String accessKey, String path, int statusCode, long latencyMs) {
        UsageMapper.UsageEntry entry = new UsageMapper.UsageEntry(
                accessKey, path, statusCode, (int) Math.min(Math.max(latencyMs, 0L), Integer.MAX_VALUE));
        if (!usageQueue.offer(entry)) {
            log.debug("open usage queue full, dropping usage record ak={} path={}", accessKey, path);
        } else if (usageQueue.size() >= USAGE_BATCH_SIZE && !usageFlusher.isShutdown()) {
            usageFlusher.execute(this::flushUsageQueue);
        }
    }

    /** 将有界队列中积压的调用计量按批次刷写至 {@code open_usage_log}。 */
    public void flushUsageQueue() {
        if (usage == null || usageQueue.isEmpty()) {
            return;
        }
        while (!usageQueue.isEmpty()) {
            List<UsageMapper.UsageEntry> batch = new ArrayList<>(USAGE_BATCH_SIZE);
            if (usageQueue.drainTo(batch, USAGE_BATCH_SIZE) == 0) {
                break;
            }
            try {
                usage.insertBatch(batch);
            } catch (Exception e) {
                log.debug("flush open_usage_log batch failed size={}: {}", batch.size(), e.getMessage());
            }
        }
    }

    @PreDestroy
    public void shutdown() {
        usageFlusher.shutdown();
        try {
            if (!usageFlusher.awaitTermination(3, TimeUnit.SECONDS)) {
                usageFlusher.shutdownNow();
            }
        } catch (InterruptedException e) {
            usageFlusher.shutdownNow();
            Thread.currentThread().interrupt();
        }
        flushUsageQueue();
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
