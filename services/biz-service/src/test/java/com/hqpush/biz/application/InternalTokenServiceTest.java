package com.hqpush.biz.application;

import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.*;

/** 内部令牌双令牌轮换与 prod 门禁。 */
class InternalTokenServiceTest {

    @Test
    void acceptsCurrentAndPreviousOnly() {
        InternalTokenService svc = new InternalTokenService("new-token", "old-token", "dev");
        assertTrue(svc.matches("new-token"));
        assertTrue(svc.matches("old-token"));
        assertFalse(svc.matches("wrong"));
        assertFalse(svc.matches(null));
        assertFalse(svc.matches(""));
        assertEquals("new-token", svc.current());
    }

    @Test
    void prodRequiresNonDefaultCurrentAndPrevious() {
        assertThrows(IllegalStateException.class,
                () -> new InternalTokenService("dev-internal-token", "", "prod"));
        assertThrows(IllegalStateException.class,
                () -> new InternalTokenService("", "", "prod"));
        assertThrows(IllegalStateException.class,
                () -> new InternalTokenService("real-token", "dev-internal-token", "prod"));
        assertDoesNotThrow(() -> new InternalTokenService("real-token", "", "prod"));
    }
}
