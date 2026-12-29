package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import io.jsonwebtoken.Jwts;
import io.jsonwebtoken.security.Keys;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentMatchers;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;
import org.springframework.data.redis.core.script.RedisScript;

import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.Base64;
import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** TokenService 单测：强制 fid、无死键 refresh:fam:*、单次刷新轮换与会话族吊销。 */
class TokenServiceTest {

    private static final String UID = "01900000-0000-7000-8000-000000000042";
    private static final String SECRET = "test-jwt-secret-0123456789abcdef";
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
        when(redis.countExistingKeys(anyCollection())).thenReturn(0L);
        tokens = new TokenService(SECRET, "k1", "", "", "k0", "hqweb-key", "dev", redis, new ObjectMapper());
    }

    @Test
    void issueRefreshDoesNotWriteDeadFamilyKeyAndRotatesSingleUse() {
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any(), any(), any()))
                .thenReturn(1L);
        String oldRefresh = tokens.issueRefresh(UID);
        verify(ops, never()).set(startsWith("refresh:fam:"), anyString(), any(Duration.class));

        TokenService.Session s = tokens.rotateRefresh(oldRefresh);
        assertEquals(UID, s.uid());
        assertNotEquals(oldRefresh, s.refreshToken());
        verify(redis).execute(ArgumentMatchers.<RedisScript<Long>>any(),
                eq(List.of("refresh:" + UID)), any(), any(), any());
    }

    @Test
    void rejectsRefreshWithoutFidAndRevokesFamilyOnReuse() {
        String noFid = Jwts.builder()
                .subject(UID)
                .claim("typ", "refresh")
                .header().keyId("k1").and()
                .signWith(Keys.hmacShaKeyFor(SECRET.getBytes(StandardCharsets.UTF_8)))
                .compact();
        assertThrows(IllegalArgumentException.class, () -> tokens.rotateRefresh(noFid));

        String oldRefresh = tokens.issueRefresh(UID);
        String payload = new String(Base64.getUrlDecoder().decode(oldRefresh.split("\\.")[1]));
        String fid = payload.replaceAll(".*\"fid\":\"([^\"]+)\".*", "$1");
        when(ops.get("refresh:" + UID)).thenReturn("other-hash|" + fid);
        when(redis.execute(ArgumentMatchers.<RedisScript<Long>>any(), anyList(), any(), any(), any()))
                .thenReturn(2L);

        assertThrows(TokenService.RefreshReuseException.class, () -> tokens.rotateRefresh(oldRefresh));
        verify(redis).delete("refresh:" + UID);
        verify(ops).set(eq("refresh:revoked:" + fid), eq("1"), any(Duration.class));
        verify(redis, never()).delete(startsWith("refresh:fam:"));
    }

    @Test
    void tombstonesInvalidateAccessAndRefreshUsingSingleCountExistingKeysRtt() {
        String access = tokens.issueAccess(UID);
        String refresh = tokens.issueRefresh(UID);
        assertEquals(UID, tokens.verify(access, "access"));
        verify(redis, times(1)).countExistingKeys(argThat(keys -> keys.size() == 3
                && keys.contains("auth:deleted:" + UID)
                && keys.contains("auth:disabled:" + UID)));
        verify(redis, never()).hasKey(anyString());

        when(redis.countExistingKeys(argThat(keys -> keys.contains("auth:disabled:" + UID)))).thenReturn(1L);
        assertThrows(IllegalArgumentException.class, () -> tokens.verify(access, "access"));
        assertThrows(IllegalArgumentException.class, () -> tokens.rotateRefresh(refresh));

        tokens.revokeAllForDisabled(UID);
        verify(ops).set(eq("auth:disabled:" + UID), eq("1"), any(Duration.class));
        tokens.clearDisabled(UID);
        verify(redis).delete("auth:disabled:" + UID);
    }
}
