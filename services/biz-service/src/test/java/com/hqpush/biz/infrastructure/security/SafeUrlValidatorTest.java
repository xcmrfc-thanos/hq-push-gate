package com.hqpush.biz.infrastructure.security;

import com.hqpush.biz.application.exception.BadRequestException;
import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.*;

/** SafeUrlValidator SSRF 防护单测：覆盖集群域名与内部端口段 23001-23041。 */
class SafeUrlValidatorTest {

    @Test
    void acceptsPublicHttpsUrlsAndAllowedPorts() {
        assertEquals("https://example.com/hook",
                SafeUrlValidator.validateHttpsUrl("https://example.com/hook", 512));
        assertEquals("https://example.com:8443/hook",
                SafeUrlValidator.validateHttpsUrl("https://example.com:8443/hook", 512));
        assertEquals("https://8.8.8.8/hook",
                SafeUrlValidator.validateHttpsUrl("https://8.8.8.8/hook", 512));
        assertEquals("https://[2606:4700:4700::1111]/hook",
                SafeUrlValidator.validateHttpsUrl("https://[2606:4700:4700::1111]/hook", 512));
    }

    @Test
    void rejectsClusterDomainsAndInternalServicePortRange() {
        for (String bad : new String[]{
                "https://notify.ns-biz.svc.cluster.local/hook",
                "https://biz.cluster.local/hook",
                "https://example.com:23001/hook",
                "https://example.com:23026/hook",
                "https://example.com:23041/hook"
        }) {
            assertThrows(BadRequestException.class,
                    () -> SafeUrlValidator.validateHttpsUrl(bad, 512), bad);
        }
    }

    @Test
    void rejectsPrivateAddressesIpv6TransitionAndSensitivePorts() {
        for (String bad : new String[]{
                "http://example.com/hook",
                "https://127.0.0.1/hook",
                "https://10.0.0.1/hook",
                "https://100.100.100.200/hook",
                "https://[64:ff9b::808:808]/hook",
                "https://[2002:808:808::1]/hook",
                "https://[2001::1]/hook",
                "https://[::ffff:127.0.0.1]/hook",
                "https://example.com:6379/hook",
                "https://example.com:5432/hook"
        }) {
            assertThrows(BadRequestException.class,
                    () -> SafeUrlValidator.validateHttpsUrl(bad, 512), bad);
        }
    }
}
