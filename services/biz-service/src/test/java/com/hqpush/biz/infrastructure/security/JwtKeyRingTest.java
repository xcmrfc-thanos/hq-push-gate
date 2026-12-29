package com.hqpush.biz.infrastructure.security;

import com.fasterxml.jackson.databind.ObjectMapper;
import io.jsonwebtoken.Jwts;
import io.jsonwebtoken.security.Keys;
import org.junit.jupiter.api.Test;

import java.nio.charset.StandardCharsets;
import java.util.Base64;

import static org.junit.jupiter.api.Assertions.*;

/** JwtKeyRing 单测：强制 kid 精确定位验签、拒绝无 kid 令牌与 prod 弱密钥门禁。 */
class JwtKeyRingTest {

    private static final String OLD = "old-secret-0123456789abcdef0123456789";
    private static final String NEW = "new-secret-0123456789abcdef0123456789";
    private final ObjectMapper om = new ObjectMapper();

    @Test
    void signsWithPrimaryKidAndVerifiesOldAndNewKeysByKid() {
        JwtKeyRing oldRing = new JwtKeyRing("", OLD, "k1", "", "k0", "dev", om);
        String oldToken = sign(oldRing, "uid-1");

        JwtKeyRing grace = new JwtKeyRing("k2=" + NEW + ",k1=" + OLD, "", "", "", "", "dev", om);
        assertEquals("k2", grace.primaryKid());
        assertEquals("uid-1", grace.parse(oldToken).getSubject());

        String newToken = sign(grace, "uid-2");
        String header = new String(Base64.getUrlDecoder().decode(newToken.split("\\.")[0]), StandardCharsets.UTF_8);
        assertTrue(header.contains("\"kid\":\"k2\""), header);
        assertEquals("uid-2", grace.parse(newToken).getSubject());
    }

    @Test
    void rejectsMissingKidAndUnknownKidWithoutBruteLoop() {
        JwtKeyRing ring = new JwtKeyRing("k2=" + NEW + ",k1=" + OLD, "", "", "", "", "dev", om);
        String noKidToken = Jwts.builder()
                .subject("uid-nokid")
                .claim("typ", "access")
                .signWith(Keys.hmacShaKeyFor(OLD.getBytes(StandardCharsets.UTF_8)))
                .compact();
        IllegalArgumentException missing = assertThrows(IllegalArgumentException.class, () -> ring.parse(noKidToken));
        assertTrue(missing.getMessage().contains("kid"));

        String unknownKid = sign(new JwtKeyRing("k3=" + OLD, "", "", "", "", "dev", om), "uid");
        assertThrows(IllegalArgumentException.class, () -> ring.parse(unknownKid));
    }

    @Test
    void prodRejectsWeakOrDevKeys() {
        assertThrows(IllegalStateException.class,
                () -> new JwtKeyRing("", "dev-jwt-secret", "k1", "", "k0", "prod", om));
        assertThrows(IllegalStateException.class,
                () -> new JwtKeyRing("", "short-secret", "k1", "", "k0", "prod", om));
        assertThrows(IllegalStateException.class,
                () -> new JwtKeyRing("k2=" + NEW + ",k1=short", "", "", "", "", "prod", om));
        assertDoesNotThrow(() -> new JwtKeyRing("", NEW, "k1", OLD, "k0", "prod", om));
    }

    private static String sign(JwtKeyRing ring, String uid) {
        return Jwts.builder()
                .subject(uid)
                .claim("typ", "access")
                .header().keyId(ring.primaryKid()).and()
                .signWith(ring.primaryKey())
                .compact();
    }
}
