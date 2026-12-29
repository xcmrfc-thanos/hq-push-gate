package com.hqpush.biz.infrastructure.security;

import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.*;

/** 内部服务共享令牌双令牌轮换与 prod 门禁单测。 */
class InternalTokenServiceTest {

    @Test
    void matchesCurrentAndPreviousTokensAndRejectsInvalid() {
        InternalTokenService svc = new InternalTokenService("cur-token", "prev-token", "dev");
        assertEquals("cur-token", svc.current());
        assertTrue(svc.matches("cur-token"));
        assertTrue(svc.matches("prev-token"));
        assertFalse(svc.matches("wrong"));
        assertFalse(svc.matches(null));
    }

    @Test
    void prodRejectsDefaultOrBlankToken() {
        assertThrows(IllegalStateException.class, () -> new InternalTokenService("", "", "prod"));
        assertThrows(IllegalStateException.class,
                () -> new InternalTokenService(InternalTokenService.DEV_DEFAULT, "", "prod"));
        assertThrows(IllegalStateException.class,
                () -> new InternalTokenService("prod-secret", InternalTokenService.DEV_DEFAULT, "prod"));
        assertDoesNotThrow(() -> new InternalTokenService("prod-secret", "old-prod-secret", "prod"));
    }
}
