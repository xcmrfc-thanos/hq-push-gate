package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import io.jsonwebtoken.Claims;
import io.jsonwebtoken.Jwts;
import org.junit.jupiter.api.Test;

import java.nio.charset.StandardCharsets;

import static org.junit.jupiter.api.Assertions.*;

/** JWT 密钥环：kid 签发/旧钥灰度验签/prod 弱密钥门禁。 */
class JwtKeyRingTest {

    private static final String OLD = "old-secret-0123456789abcdef0123456789";
    private static final String NEW = "new-secret-0123456789abcdef0123456789";
    @Test
    void signsWithNewestKidAndAcceptsOldAndNewDuringGrace() {
        JwtKeyRing oldRing = new JwtKeyRing("", OLD, "k1", "", "k0", "dev");
        String oldToken = sign(oldRing, "uid-1");

        JwtKeyRing grace = new JwtKeyRing("k2=" + NEW + ",k1=" + OLD, "", "", "", "", "dev");
        assertEquals("k2", grace.primaryKid());
        Claims fromOld = grace.parse(oldToken);
        assertEquals("uid-1", fromOld.getSubject());

        String newToken = sign(grace, "uid-2");
        String header = new String(java.util.Base64.getUrlDecoder().decode(newToken.split("\\.")[0]), StandardCharsets.UTF_8);
        assertTrue(header.contains("\"kid\":\"k2\""), header);
        assertEquals("uid-2", grace.parse(newToken).getSubject());
    }

    @Test
    void previousSecretConfigWorksWithoutKeysSpec() {
        JwtKeyRing oldRing = new JwtKeyRing("", OLD, "k1", "", "k0", "dev");
        String oldToken = sign(oldRing, "uid-old");
        JwtKeyRing newRing = new JwtKeyRing("", NEW, "k2", OLD, "k1", "dev");
        assertEquals("uid-old", newRing.parse(oldToken).getSubject());
        assertEquals("k2", newRing.primaryKid());
    }

    @Test
    void rejectsUnknownKidAndWrongKey() {
        JwtKeyRing ring = new JwtKeyRing("k2=" + NEW, "", "", "", "", "dev");
        String other = sign(new JwtKeyRing("k3=" + OLD, "", "", "", "", "dev"), "uid");
        assertThrows(IllegalArgumentException.class, () -> ring.parse(other));
    }

    @Test
    void prodRejectsWeakOrDevKeys() {
        assertThrows(IllegalStateException.class,
                () -> new JwtKeyRing("", "dev-jwt-secret", "k1", "", "k0", "prod"));
        assertThrows(IllegalStateException.class,
                () -> new JwtKeyRing("", "short-secret", "k1", "", "k0", "prod"));
        assertThrows(IllegalStateException.class,
                () -> new JwtKeyRing("k2=" + NEW + ",k1=short", "", "", "", "", "prod"));
        assertDoesNotThrow(() -> new JwtKeyRing("", NEW, "k1", OLD, "k0", "prod"));
    }

    @Test
    void legacyTokenWithoutKidAccepted() {
        JwtKeyRing ring = new JwtKeyRing("k2=" + NEW + ",k1=" + OLD, "", "", "", "", "dev");
        // 无 kid 的旧 token 用旧钥签名
        javax.crypto.SecretKey key = io.jsonwebtoken.security.Keys.hmacShaKeyFor(
                OLD.getBytes(StandardCharsets.UTF_8));
        String legacy = Jwts.builder().subject("uid-legacy").claim("typ", "access")
                .signWith(key).compact();
        assertEquals("uid-legacy", ring.parse(legacy).getSubject());
    }

    private static String sign(JwtKeyRing ring, String uid) {
        return Jwts.builder()
                .subject(uid)
                .claim("typ", "access")
                .header().keyId(ring.primaryKid()).and()
                .signWith(ring.primaryKey())
                .compact();
    }

    @Test
    void injectedObjectMapperWorksForKidExtraction() {
        JwtKeyRing ring = new JwtKeyRing("k2=" + NEW + ",k1=" + OLD, "", "", "", "", "dev", new ObjectMapper());
        String token = sign(ring, "uid-injected");
        assertEquals("uid-injected", ring.parse(token).getSubject());
        JwtKeyRing oldRing = new JwtKeyRing("", OLD, "k1", "", "k0", "dev", new ObjectMapper());
        String oldToken = sign(oldRing, "uid-old");
        assertEquals("uid-old", ring.parse(oldToken).getSubject());
    }
}
