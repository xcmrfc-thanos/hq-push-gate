package com.hqpush.biz.infrastructure.security;

import com.hqpush.biz.application.exception.SecretStorageUnavailableException;
import org.junit.jupiter.api.Test;

import java.nio.charset.StandardCharsets;

import static org.junit.jupiter.api.Assertions.*;

/**
 * SecretBox 跨语言兼容向量、缓存密钥环与 fail-closed v1 约束单测。
 */
class SecretBoxTest {

    private static final String TEST_KEY_HEX =
            "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f";
    private static final String PLAINTEXT = "sk-" + "a".repeat(64);
    private static final String JAVA_UNPADDED_VECTOR =
            "v1:k1:AAECAwQFBgcICQoLNGn7eqSEo3rsIPbq0IgZDOK35lWRGj4dWQaE5HwIYdNgcc-dzqBz-RXFHozp5klZjzgB7Du3wrte9kt4eYKUj5Fdp9k-cryjtVj1fY4zIviAyg8";
    private static final String GO_PADDED_VECTOR = JAVA_UNPADDED_VECTOR + "=";

    @Test
    void decryptsCrossLanguageVectorsAndRoundTripsWithCachedKeyRing() {
        SecretBox box = new SecretBox("k1=" + TEST_KEY_HEX);
        assertTrue(box.isConfigured());
        assertEquals(PLAINTEXT, box.decrypt(JAVA_UNPADDED_VECTOR));
        assertEquals(PLAINTEXT, box.decrypt(GO_PADDED_VECTOR));

        String ct = box.encrypt(PLAINTEXT);
        assertTrue(ct.startsWith("v1:k1:"));
        assertFalse(ct.contains("="));
        assertEquals(PLAINTEXT, box.decrypt(ct));
    }

    @Test
    void failsClosedWhenUnconfiguredOrNonV1Ciphertext() {
        SecretBox unconfigured = new SecretBox("");
        assertFalse(unconfigured.isConfigured());
        assertThrows(SecretStorageUnavailableException.class, () -> unconfigured.encrypt("secret"));
        assertThrows(SecretStorageUnavailableException.class, () -> unconfigured.decrypt(JAVA_UNPADDED_VECTOR));
        assertThrows(IllegalStateException.class, unconfigured::requireConfigured);

        SecretBox configured = new SecretBox("k1=" + TEST_KEY_HEX);
        assertThrows(IllegalArgumentException.class, () -> configured.decrypt("plaintext-secret"));
        assertThrows(IllegalArgumentException.class, () -> configured.decrypt("v2:k1:abc"));
        assertThrows(IllegalArgumentException.class, () -> configured.decrypt("v1:unknown:abc"));
    }

    @Test
    void rejectsMalformedKeySpecsAndHashesSha256() {
        assertThrows(IllegalStateException.class, () -> new SecretBox("noequals"));
        assertThrows(IllegalStateException.class, () -> new SecretBox("k1=deadbeef"));
        assertEquals(64, SecretBox.sha256Hex("hello".getBytes(StandardCharsets.UTF_8)).length());
        assertEquals("abc***7890", SecretBox.mask("abcdef1234567890"));
    }
}
