package com.hqpush.biz.application;

import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.*;

class SecretsStartupValidatorTest {

    @Test
    void devDoesNotRequireMasterKeys() {
        assertDoesNotThrow(() -> new SecretsStartupValidator("dev").validate());
    }

    @Test
    void prodWithoutMasterKeysFailsFast() {
        if (System.getenv("HQ_MASTER_KEYS") != null && !System.getenv("HQ_MASTER_KEYS").isBlank()) {
            return; // 环境已注入主密钥时跳过
        }
        var ex = assertThrows(IllegalStateException.class,
                () -> new SecretsStartupValidator("prod").validate());
        assertTrue(ex.getMessage().contains("HQ_MASTER_KEYS"));
    }
}
