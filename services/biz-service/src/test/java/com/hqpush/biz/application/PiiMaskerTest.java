package com.hqpush.biz.application;

import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.*;

class PiiMaskerTest {

    @Test
    void masksPhoneKeepingPrefixAndSuffix() {
        assertEquals("138****8000", PiiMasker.maskPhone("13800138000"));
        assertEquals("", PiiMasker.maskPhone(null));
        assertEquals("", PiiMasker.maskPhone("  "));
        assertEquals("***34", PiiMasker.maskPhone("1234"));
    }

    @Test
    void masksEmailKeepingFirstLocalCharAndDomain() {
        assertEquals("a***@example.com", PiiMasker.maskEmail("alice@example.com"));
        assertEquals("*@example.com", PiiMasker.maskEmail("a@example.com"));
        assertEquals("***", PiiMasker.maskEmail("not-an-email"));
        assertEquals("", PiiMasker.maskEmail(null));
    }

    @Test
    void genericMaskDetectsType() {
        assertEquals("a***@example.com", PiiMasker.mask("alice@example.com"));
        assertEquals("139****9999", PiiMasker.mask("13912349999"));
        assertEquals("***", PiiMasker.mask("secret-token"));
    }
}
