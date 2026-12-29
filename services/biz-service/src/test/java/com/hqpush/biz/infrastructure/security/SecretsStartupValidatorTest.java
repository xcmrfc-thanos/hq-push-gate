package com.hqpush.biz.infrastructure.security;

import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.*;

/** 生产主密钥启动门禁单测。 */
class SecretsStartupValidatorTest {

    @Test
    void devAllowsMissingKeysAndProdRequiresConfiguredSecretBox() {
        SecretBox empty = new SecretBox("");
        assertDoesNotThrow(() -> new SecretsStartupValidator(empty, "dev").validate());
        assertThrows(IllegalStateException.class, () -> new SecretsStartupValidator(empty, "prod").validate());

        SecretBox configured = new SecretBox("k1=" + "ab".repeat(32));
        assertDoesNotThrow(() -> new SecretsStartupValidator(configured, "prod").validate());
    }
}
