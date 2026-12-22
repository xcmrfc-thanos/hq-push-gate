package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import io.jsonwebtoken.Claims;
import io.jsonwebtoken.Jwts;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentMatchers;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;
import org.springframework.data.redis.core.script.RedisScript;

import java.time.Duration;
import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** TokenService：refresh 单次使用轮换 + reuse 吊销会话族 + 账号删除墓碑。 */
class TokenServiceTest {

    private static final String UID = "01900000-0000-7000-8000-000000000042";
    private StringRedisTemplate redis;
    private ValueOperations<String, String> ops;
    private TokenService tokens;

    @BeforeEach
    @SuppressWarnings("unchecked")
    void setup() {
        redis = Mockito.mock(StringRedisTemplate.class);
        ops = Mockito.mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(ops);
        when(redis.hasKey(anyString())).thenReturn(false);
        tokens = new TokenService("test-jwt-secret-0123456789abcdef", "hqweb-key", "dev", redis);
    }

    @Test
    void accessTokenCarriesUidKeyTypClaims() {
        String token = tokens.issueAccess(UID);
        Claims c = Jwts.parser()
                .verifyWith(io.jsonwebtoken.security.Keys.hmacShaKeyFor(
                        pad("test-jwt-secret-0123456789abcdef".getBytes(java.nio.charset.StandardCharsets.UTF_8))))
                .build().parseSignedClaims(token).getPayload();
        assertEquals(UID, c.getSubject());
        assertEquals(UID, c.get("uid"));
        assertEquals("access", c.get("typ"));
        assertEquals("hqweb-key", c.get("key"));
        assertEquals(UID, tokens.verify(token, "access"));
    }

    @Test
    void refreshTokenRotationIsSingleUse() {
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any(), any(), any()))
                .thenReturn(1L);
        String oldRefresh = tokens.issueRefresh(UID);
        TokenService.Session s = tokens.rotateRefresh(oldRefresh);
        assertEquals(UID, s.uid());
        assertNotEquals(oldRefresh, s.refreshToken());
        assertNotNull(s.accessToken());
        verify(redis).execute(ArgumentMatchers.<RedisScript<Long>>any(),
                eq(List.of("refresh:" + UID)), any(), any(), any());
    }

    @Test
    void reusedRefreshTokenRevokesWholeFamily() {
        String oldRefresh = tokens.issueRefresh(UID);
        // 当前存储值（模拟已被轮换后的新 token 哈希，但同 fid）
        String oldHash = TokenService.sha256(oldRefresh);
        String header = new String(java.util.Base64.getUrlDecoder().decode(oldRefresh.split("\\.")[1]));
        String fid = header.replaceAll(".*\"fid\":\"([^\"]+)\".*", "$1");
        when(ops.get("refresh:" + UID)).thenReturn("some-other-hash|" + fid);
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any(), any(), any()))
                .thenReturn(2L);

        var ex = assertThrows(TokenService.RefreshReuseException.class, () -> tokens.rotateRefresh(oldRefresh));
        assertTrue(ex.getMessage().contains("reuse"));
        verify(redis).delete("refresh:" + UID);
        verify(redis).delete("refresh:fam:" + fid);
        verify(ops).set(eq("refresh:revoked:" + fid), eq("1"), any(Duration.class));
    }

    @Test
    void deletedAccountTombstoneInvalidatesAccessToken() {
        String access = tokens.issueAccess(UID);
        when(redis.hasKey("auth:deleted:" + UID)).thenReturn(true);
        assertThrows(IllegalArgumentException.class, () -> tokens.verify(access, "access"));
    }

    @Test
    void logoutRevokesCurrentRefreshAndFamilyKey() {
        String refresh = tokens.issueRefresh(UID);
        String header = new String(java.util.Base64.getUrlDecoder().decode(refresh.split("\\.")[1]));
        String fid = header.replaceAll(".*\"fid\":\"([^\"]+)\".*", "$1");
        when(ops.get("refresh:" + UID)).thenReturn("hash|" + fid);
        tokens.revokeRefresh(UID);
        verify(redis).delete("refresh:" + UID);
        verify(redis).delete("refresh:fam:" + fid);
    }

    @Test
    void prodRejectsDefaultJwtSecret() {
        assertThrows(IllegalStateException.class,
                () -> new TokenService("dev-jwt-secret", "hqweb-key", "prod", redis));
    }

    private static byte[] pad(byte[] raw) {
        byte[] out = new byte[32];
        System.arraycopy(raw, 0, out, 0, Math.min(raw.length, 32));
        for (int i = raw.length; i < 32; i++) out[i] = '0';
        return out;
    }

    @Test
    void disabledAccountKeyInvalidatesAccessAndRefreshTokens() {
        String access = tokens.issueAccess(UID);
        String refresh = tokens.issueRefresh(UID);
        when(redis.hasKey("auth:disabled:" + UID)).thenReturn(true);
        assertThrows(IllegalArgumentException.class, () -> tokens.verify(access, "access"));
        assertThrows(IllegalArgumentException.class, () -> tokens.verifyRefresh(refresh));
        assertThrows(IllegalArgumentException.class, () -> tokens.rotateRefresh(refresh));
    }

    @Test
    void revokeAllForDisabledWritesDisabledTombstone() {
        tokens.revokeAllForDisabled(UID);
        verify(redis).delete("refresh:" + UID);
        verify(ops).set(eq("auth:disabled:" + UID), eq("1"), any(Duration.class));
    }

    @Test
    void clearDisabledDeletesDisabledTombstone() {
        tokens.clearDisabled(UID);
        verify(redis).delete("auth:disabled:" + UID);
    }

    @Test
    void containerObjectMapperConstructorVerifiesAccessToken() {
        TokenService injected = new TokenService("test-jwt-secret-0123456789abcdef", "k1", "",
                "", "k0", "hqweb-key", "dev", redis, new ObjectMapper());
        String access = injected.issueAccess(UID);
        assertEquals(UID, injected.verify(access, "access"));
    }
}
