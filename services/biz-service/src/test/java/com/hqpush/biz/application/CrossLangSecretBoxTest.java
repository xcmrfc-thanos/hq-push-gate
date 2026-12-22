package com.hqpush.biz.application;

import org.junit.jupiter.api.Test;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.*;

/**
 * 跨语言密文互操作回归（契约 K1）：Java SecretBox ↔ Go secretx。
 * 固定测试向量（仅回归用测试 key，非真实凭据）：
 * - key: 000102...1f (32B), kid: k1
 * - plaintext: 67B "sk-" + 64*a
 * - nonce: 000102...0b (12B), AAD="k1"
 * Java 侧重验证无填充向量与带填充（Go Encrypt 风格）向量均可解密并完成加解密闭环。
 * SecretBox 主密钥仅从环境变量读取，故在子 JVM 注入固定测试 key 执行真实解密路径。
 */
class CrossLangSecretBoxTest {

    private static final String TEST_KEY_HEX =
            "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f";
    private static final String PLAINTEXT =
            "sk-" + "a".repeat(64);
    private static final String JAVA_UNPADDED_VECTOR =
            "v1:k1:AAECAwQFBgcICQoLNGn7eqSEo3rsIPbq0IgZDOK35lWRGj4dWQaE5HwIYdNgcc-dzqBz-RXFHozp5klZjzgB7Du3wrte9kt4eYKUj5Fdp9k-cryjtVj1fY4zIviAyg8";
    private static final String GO_PADDED_VECTOR = JAVA_UNPADDED_VECTOR + "=";

    @Test
    void javaEncryptWithProducesUnpaddedV1Format() {
        assertEquals(67, PLAINTEXT.getBytes(StandardCharsets.UTF_8).length);
        byte[] key = hex(TEST_KEY_HEX);
        String token = SecretBox.encryptWith(PLAINTEXT, "k1", key);
        assertTrue(token.startsWith("v1:k1:"), "token must use v1:k1 format: " + token);
        assertFalse(token.contains("="), "Java SecretBox must emit unpadded base64url: " + token);
        assertFalse(token.contains("+") || token.contains("/"), "token must be base64url: " + token);
        // 同一固定 nonce+key 的 Java 向量结构校验（67B 明文 + 12B nonce + 16B tag）。
        String b64 = JAVA_UNPADDED_VECTOR.substring("v1:k1:".length());
        assertFalse(b64.contains("="));
        assertEquals(127, b64.length()); // 95B blob (12B nonce + 67B ct + 16B tag) unpadded base64url
    }

    @Test
    void decryptsCrossLanguageVectorsAndRoundTripsInChildJvm() throws Exception {
        String classpath = System.getProperty("surefire.test.class.path");
        if (classpath == null || classpath.isBlank()) {
            classpath = System.getProperty("java.class.path");
        }
        assertNotNull(classpath, "java classpath unavailable");
        Path javaBin = Path.of(System.getProperty("java.home"), "bin", "java");

        ProcessBuilder pb = new ProcessBuilder(
                javaBin.toString(), "-cp", classpath, CrossLangSecretBoxTest.class.getName());
        pb.environment().put("HQ_MASTER_KEYS", "k1=" + TEST_KEY_HEX);
        pb.redirectErrorStream(true);
        Process p = pb.start();
        boolean finished = p.waitFor(30, TimeUnit.SECONDS);
        String output = new String(p.getInputStream().readAllBytes(), StandardCharsets.UTF_8);
        if (!finished) {
            p.destroyForcibly();
            fail("child JVM timed out: " + output);
        }
        assertEquals(0, p.exitValue(), "child JVM failed:\n" + output);
        assertTrue(output.contains("CROSSLANG_OK"), "child output missing marker:\n" + output);
    }

    private static byte[] hex(String s) {
        byte[] out = new byte[s.length() / 2];
        for (int i = 0; i < out.length; i++) {
            out[i] = (byte) Integer.parseInt(s.substring(i * 2, i * 2 + 2), 16);
        }
        return out;
    }

    /** 子 JVM 入口：在注入固定测试主密钥后走真实 SecretBox 解密/加密闭环。 */
    public static void main(String[] args) throws IOException {
        try {
            String fromJavaVector = SecretBox.decrypt(JAVA_UNPADDED_VECTOR);
            if (!PLAINTEXT.equals(fromJavaVector)) {
                throw new AssertionError("decrypt Java unpadded vector mismatch");
            }
            String fromGoPadded = SecretBox.decrypt(GO_PADDED_VECTOR);
            if (!PLAINTEXT.equals(fromGoPadded)) {
                throw new AssertionError("decrypt padded (Go-style) vector mismatch");
            }
            String token = SecretBox.encrypt(PLAINTEXT);
            if (!token.startsWith("v1:k1:") || token.contains("=")) {
                throw new AssertionError("Java encrypt format mismatch: " + token);
            }
            String roundtrip = SecretBox.decrypt(token);
            if (!PLAINTEXT.equals(roundtrip)) {
                throw new AssertionError("Java encrypt->decrypt roundtrip mismatch");
            }
            System.out.println("CROSSLANG_OK");
        } catch (Throwable t) {
            t.printStackTrace(System.out);
            System.exit(1);
        }
    }
}
