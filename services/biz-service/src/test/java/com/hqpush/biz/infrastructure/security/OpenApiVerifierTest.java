package com.hqpush.biz.infrastructure.security;

import com.hqpush.biz.application.exception.OpenApiException;
import com.hqpush.biz.domain.DeveloperConfig;
import com.hqpush.biz.infrastructure.persistence.DeveloperMapper;
import com.hqpush.biz.infrastructure.persistence.UsageMapper;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;
import org.mockito.ArgumentMatchers;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;
import org.springframework.data.redis.core.script.RedisScript;

import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** OpenApiVerifier 单测：RFC3986 查询规范化、fail-closed v1 密文校验、防重放与限流顺序。 */
class OpenApiVerifierTest {

    private static final String TEST_KEY = "01".repeat(32);
    private static final String PLAIN_SECRET = "sk_test_1234567890abcdef";
    private static final String AK = "ak_test";

    private DeveloperMapper devs;
    private StringRedisTemplate redis;
    private ValueOperations<String, String> valueOps;
    private UsageMapper usageMapper;
    private SecretBox secretBox;
    private OpenApiVerifier verifier;

    @BeforeEach
    @SuppressWarnings("unchecked")
    void setup() {
        devs = Mockito.mock(DeveloperMapper.class);
        redis = Mockito.mock(StringRedisTemplate.class);
        valueOps = Mockito.mock(ValueOperations.class);
        usageMapper = Mockito.mock(UsageMapper.class);
        when(redis.opsForValue()).thenReturn(valueOps);
        when(valueOps.setIfAbsent(anyString(), anyString(), any(Duration.class))).thenReturn(true);
        secretBox = new SecretBox("k1=" + TEST_KEY);
        verifier = new OpenApiVerifier(devs, redis, usageMapper, secretBox);

        DeveloperConfig dev = new DeveloperConfig();
        dev.setUserId("01900000-0000-7000-8000-000000000007");
        dev.setAccessKey(AK);
        dev.setAppSecret(secretBox.encrypt(PLAIN_SECRET));
        when(devs.findByAccessKey(AK)).thenReturn(dev);
    }

    @AfterEach
    void tearDown() {
        if (verifier != null) {
            verifier.shutdown();
        }
    }

    @Test
    void happyPathWithRfc3986CanonicalQuery() {
        assertEquals("a=hello%20world&a=z&b=1%2F2",
                OpenApiVerifier.canonicalQuery("b=1/2&a=z&a=hello+world"));

        String ts = String.valueOf(System.currentTimeMillis());
        String rawQuery = "b=1&a=hello+world";
        String canonical = OpenApiVerifier.canonicalQuery(rawQuery);
        String sig = hmac(PLAIN_SECRET, OpenApiVerifier.stringToSign(
                "GET", "/open/v1/developer/config", canonical, ts, "n1", ""));
        DeveloperConfig out = verifier.verify("GET", "/open/v1/developer/config", rawQuery, "",
                AK, ts, "n1", sig);
        assertEquals(AK, out.getAccessKey());

        ArgumentCaptor<Duration> ttl = ArgumentCaptor.forClass(Duration.class);
        verify(valueOps).setIfAbsent(eq("open:nonce:ak_test:n1"), eq("1"), ttl.capture());
        assertEquals(Duration.ofSeconds(600), ttl.getValue());
    }

    @Test
    void rejectsPlaintextStoredAppSecretFailClosed() {
        DeveloperConfig legacy = new DeveloperConfig();
        legacy.setUserId("u-legacy");
        legacy.setAccessKey("ak_legacy");
        legacy.setAppSecret("sk_plaintext_forbidden");
        when(devs.findByAccessKey("ak_legacy")).thenReturn(legacy);

        String ts = String.valueOf(System.currentTimeMillis());
        OpenApiException ex = assertThrows(OpenApiException.class, () ->
                verifier.verify("GET", "/open/v1/developer/config", "", "", "ak_legacy", ts, "n1", "sig"));
        assertEquals(503, ex.getHttpStatus());
        assertEquals(50311, ex.getCode());
    }

    @Test
    @SuppressWarnings("unchecked")
    void validatesWindowSignatureRateLimitAndNonceOrder() {
        String oldTs = String.valueOf(System.currentTimeMillis() - 400_000);
        OpenApiException oldEx = assertThrows(OpenApiException.class, () ->
                verifier.verify("GET", "/open/v1/developer/config", "", "", AK, oldTs, "n2", "sig"));
        assertEquals(40105, oldEx.getCode());

        String ts = String.valueOf(System.currentTimeMillis());
        assertThrows(OpenApiException.class, () ->
                verifier.verify("GET", "/open/v1/developer/config", "", "", AK, ts, "n3", "deadbeef"));
        verify(redis, never()).execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any());

        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(601L);
        String goodSig = hmac(PLAIN_SECRET, OpenApiVerifier.stringToSign(
                "GET", "/open/v1/developer/config", "", ts, "n4", ""));
        OpenApiException rlEx = assertThrows(OpenApiException.class, () ->
                verifier.verify("GET", "/open/v1/developer/config", "", "", AK, ts, "n4", goodSig));
        assertEquals(429, rlEx.getHttpStatus());
        assertEquals(42901, rlEx.getCode());

        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any())).thenReturn(1L);
        when(valueOps.setIfAbsent(anyString(), anyString(), any(Duration.class))).thenReturn(false);
        OpenApiException replay = assertThrows(OpenApiException.class, () ->
                verifier.verify("GET", "/open/v1/developer/config", "", "", AK, ts, "n4", goodSig));
        assertEquals(40106, replay.getCode());
    }

    @Test
    @SuppressWarnings("unchecked")
    void cachesDeveloperConfigAndFlushesUsageInBatchesOnShutdown() {
        String ts = String.valueOf(System.currentTimeMillis());
        String sig1 = hmac(PLAIN_SECRET, OpenApiVerifier.stringToSign(
                "GET", "/open/v1/developer/config", "", ts, "c1", ""));
        String sig2 = hmac(PLAIN_SECRET, OpenApiVerifier.stringToSign(
                "GET", "/open/v1/developer/config", "", ts, "c2", ""));
        verifier.verify("GET", "/open/v1/developer/config", "", "", AK, ts, "c1", sig1);
        verifier.verify("GET", "/open/v1/developer/config", "", "", AK, ts, "c2", sig2);
        verify(devs, times(1)).findByAccessKey(AK);

        verifier.invalidateDeveloperCache(AK);
        String sig3 = hmac(PLAIN_SECRET, OpenApiVerifier.stringToSign(
                "GET", "/open/v1/developer/config", "", ts, "c3", ""));
        verifier.verify("GET", "/open/v1/developer/config", "", "", AK, ts, "c3", sig3);
        verify(devs, times(2)).findByAccessKey(AK);

        verifier.recordUsage(AK, "/open/v1/a", 200, 12);
        verifier.recordUsage(AK, "/open/v1/b", 401, 5);
        verifier.shutdown();
        ArgumentCaptor<List<UsageMapper.UsageEntry>> cap = ArgumentCaptor.forClass(List.class);
        verify(usageMapper, atLeastOnce()).insertBatch(cap.capture());
        int total = cap.getAllValues().stream().mapToInt(List::size).sum();
        assertEquals(2, total);
        verify(usageMapper, never()).insert(anyString(), anyString(), anyInt(), anyInt());
    }

    private static String hmac(String secret, String data) {
        try {
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(secret.getBytes(StandardCharsets.UTF_8), "HmacSHA256"));
            StringBuilder sb = new StringBuilder();
            for (byte b : mac.doFinal(data.getBytes(StandardCharsets.UTF_8))) {
                sb.append(Character.forDigit((b >> 4) & 0xF, 16)).append(Character.forDigit(b & 0xF, 16));
            }
            return sb.toString();
        } catch (Exception e) {
            throw new IllegalStateException(e);
        }
    }
}
