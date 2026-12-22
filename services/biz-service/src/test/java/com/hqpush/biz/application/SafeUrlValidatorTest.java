package com.hqpush.biz.application;

import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.*;

class SafeUrlValidatorTest {

    @Test
    void acceptsPublicHttpsUrlsAndAllowedPorts() {
        assertEquals("https://example.com/hook",
                SafeUrlValidator.validateHttpsUrl("https://example.com/hook", 512));
        assertEquals("https://example.com:443/hook",
                SafeUrlValidator.validateHttpsUrl("https://example.com:443/hook", 512));
        assertEquals("https://example.com:8443/hook",
                SafeUrlValidator.validateHttpsUrl("https://example.com:8443/hook", 512));
        assertEquals("https://8.8.8.8/hook",
                SafeUrlValidator.validateHttpsUrl("https://8.8.8.8/hook", 512));
        assertEquals("https://[2606:4700:4700::1111]/hook",
                SafeUrlValidator.validateHttpsUrl("https://[2606:4700:4700::1111]/hook", 512));
    }

    @Test
    void rejectsIpv6TransitionAndCompatibleSegments() {
        for (String bad : new String[]{
                "https://[64:ff9b::7f00:1]/hook",          // NAT64 well-known /96
                "https://[64:ff9b::808:808]/hook",         // NAT64 well-known /96（公网 IPv4 也拒绝）
                "https://[64:ff9b:1::1]/hook",             // NAT64 local-use /48
                "https://[2002:7f00:1::1]/hook",           // 6to4 /16
                "https://[2002:808:808::1]/hook",          // 6to4 /16
                "https://[2001::1]/hook",                  // Teredo /32
                "https://[::8.8.8.8]/hook",                // IPv4-compatible /96
                "https://[::127.0.0.1]/hook",              // IPv4-compatible /96 内网
                "https://[::ffff:127.0.0.1]/hook",         // IPv4-mapped 内网
                "https://[fc00::1]/hook",                  // ULA
                "https://[fe80::1]/hook"                   // 链路本地
        }) {
            assertThrows(RuleService.BadRequestException.class,
                    () -> SafeUrlValidator.validateHttpsUrl(bad, 512), bad);
        }
    }

    @Test
    void rejectsSensitiveOrPrivilegedPorts() {
        for (String bad : new String[]{
                "https://example.com:22/hook",
                "https://example.com:25/hook",
                "https://example.com:81/hook",
                "https://example.com:3306/hook",
                "https://example.com:5432/hook",
                "https://example.com:6379/hook",
                "https://example.com:9200/hook",
                "https://example.com:11211/hook",
                "https://example.com:2375/hook",
                "https://example.com:27017/hook",
                "https://example.com:10250/hook"
        }) {
            assertThrows(RuleService.BadRequestException.class,
                    () -> SafeUrlValidator.validateHttpsUrl(bad, 512), bad);
        }
    }
}
