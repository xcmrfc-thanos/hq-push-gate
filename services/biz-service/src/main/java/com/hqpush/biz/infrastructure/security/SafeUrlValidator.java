package com.hqpush.biz.infrastructure.security;

import com.hqpush.biz.application.exception.BadRequestException;

import java.net.InetAddress;
import java.net.URI;
import java.util.Locale;
import java.util.Set;

/**
 * 出站 HTTPS URL 安全校验器（防 SSRF：仅允许 HTTPS，拒绝 userinfo、集群内域名、内网端口与保留 IP）。
 */
public final class SafeUrlValidator {

    private static final int INTERNAL_PORT_MIN = 23001;
    private static final int INTERNAL_PORT_MAX = 23041;

    private static final Set<Integer> SENSITIVE_PORTS = Set.of(
            22, 23, 25, 53, 110, 111, 135, 137, 138, 139, 143, 389, 445, 465, 587, 993, 995,
            1080, 1433, 1521, 2049, 2181, 2375, 2376, 2379, 2380, 3306, 3389, 5432, 5672,
            5900, 6379, 6443, 7001, 8500, 9042, 9200, 9300, 10250, 11211, 15672, 27017);

    private SafeUrlValidator() {
    }

    /** 校验出站 URL 安全性并返回去除首尾空白后的规范 URL。 */
    public static String validateHttpsUrl(String raw, int maxLen) {
        if (raw == null || raw.isBlank()) {
            throw new BadRequestException("url required");
        }
        String url = raw.trim();
        if (url.length() > maxLen) {
            throw new BadRequestException("url too long (max " + maxLen + ")");
        }
        URI uri;
        try {
            uri = new URI(url);
        } catch (Exception e) {
            throw new BadRequestException("invalid url");
        }
        if (!"https".equalsIgnoreCase(uri.getScheme())) {
            throw new BadRequestException("url must start with https://");
        }
        if (uri.getRawUserInfo() != null || uri.getUserInfo() != null) {
            throw new BadRequestException("url userinfo rejected");
        }
        if (uri.getHost() == null || uri.getHost().isBlank()) {
            throw new BadRequestException("url host required");
        }
        if (!isAllowedPort(uri.getPort())) {
            throw new BadRequestException("url port rejected");
        }
        String host = normalizeHost(uri.getHost());
        if (isBlockedHost(host)) {
            throw new BadRequestException("url host rejected");
        }
        if (host.contains(":")) {
            if (host.contains("%") || !isPublicIpv6(host)) {
                throw new BadRequestException("url private/reserved address rejected");
            }
        } else if (looksLikeIpLiteralOrVariant(host)) {
            byte[] ipv4 = parseStrictIpv4(host);
            if (ipv4 == null || !isPublicIpv4(ipv4)) {
                throw new BadRequestException("url private/reserved address rejected");
            }
        }
        return url;
    }

    private static String normalizeHost(String rawHost) {
        String host = rawHost.trim().toLowerCase(Locale.ROOT);
        if (host.startsWith("[") && host.endsWith("]")) {
            host = host.substring(1, host.length() - 1);
        }
        while (host.endsWith(".")) {
            host = host.substring(0, host.length() - 1);
        }
        return host;
    }

    private static boolean isBlockedHost(String host) {
        return host.isEmpty()
                || "localhost".equals(host)
                || host.endsWith(".localhost")
                || host.endsWith(".local")
                || host.endsWith(".internal")
                || host.endsWith(".svc.cluster.local")
                || host.endsWith(".cluster.local");
    }

    /** 仅允许默认端口(-1)、80/443 或 >=1024 且不在敏感端口与平台内部端口段 23001-23041 内的端口。 */
    private static boolean isAllowedPort(int port) {
        if (port == -1 || port == 80 || port == 443) {
            return true;
        }
        if (port < 1024 || port > 65535) {
            return false;
        }
        if (port >= INTERNAL_PORT_MIN && port <= INTERNAL_PORT_MAX) {
            return false;
        }
        return !SENSITIVE_PORTS.contains(port);
    }

    private static boolean looksLikeIpLiteralOrVariant(String host) {
        String[] labels = host.split("\\.", -1);
        for (String l : labels) {
            if (l == null || l.isEmpty()) {
                return false;
            }
            boolean digits = true;
            for (int i = 0; i < l.length(); i++) {
                char c = l.charAt(i);
                if (c < '0' || c > '9') {
                    digits = false;
                    break;
                }
            }
            boolean hex = l.startsWith("0x") && l.length() > 2 && isHex(l.substring(2));
            if (!digits && !hex) {
                return false;
            }
        }
        return true;
    }

    private static boolean isHex(String s) {
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            boolean ok = (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F');
            if (!ok) {
                return false;
            }
        }
        return true;
    }

    private static byte[] parseStrictIpv4(String host) {
        String[] parts = host.split("\\.", -1);
        if (parts.length != 4) {
            return null;
        }
        byte[] out = new byte[4];
        for (int i = 0; i < 4; i++) {
            String p = parts[i];
            if (p.isEmpty() || p.length() > 3 || (p.length() > 1 && p.charAt(0) == '0')) {
                return null;
            }
            for (int j = 0; j < p.length(); j++) {
                char c = p.charAt(j);
                if (c < '0' || c > '9') {
                    return null;
                }
            }
            int v = Integer.parseInt(p);
            if (v > 255) {
                return null;
            }
            out[i] = (byte) v;
        }
        return out;
    }

    private static boolean isPublicIpv4(byte[] b) {
        int a0 = b[0] & 0xff;
        int a1 = b[1] & 0xff;
        int a2 = b[2] & 0xff;
        if (a0 == 0 || a0 == 10 || a0 == 127 || a0 >= 224) {
            return false;
        }
        if (a0 == 100 && a1 >= 64 && a1 <= 127) {
            return false;
        }
        if (a0 == 169 && a1 == 254) {
            return false;
        }
        if (a0 == 172 && a1 >= 16 && a1 <= 31) {
            return false;
        }
        if (a0 == 192 && a1 == 168) {
            return false;
        }
        if (a0 == 192 && a1 == 0 && a2 == 0) {
            return false;
        }
        return !(a0 == 198 && (a1 == 18 || a1 == 19));
    }

    private static boolean isPublicIpv6(String host) {
        try {
            InetAddress addr = InetAddress.getByName(host);
            if (addr.isAnyLocalAddress() || addr.isLoopbackAddress() || addr.isLinkLocalAddress()
                    || addr.isSiteLocalAddress() || addr.isMulticastAddress()) {
                return false;
            }
            byte[] b = addr.getAddress();
            if (b.length != 16) {
                return false;
            }
            if (((b[0] & 0xff) & 0xfe) == 0xfc || isBlockedIpv6Transition(b)) {
                return false;
            }
            boolean mapped = true;
            for (int i = 0; i < 10; i++) {
                if (b[i] != 0) {
                    mapped = false;
                    break;
                }
            }
            if (mapped && (b[10] & 0xff) == 0xff && (b[11] & 0xff) == 0xff) {
                return isPublicIpv4(new byte[]{b[12], b[13], b[14], b[15]});
            }
            return true;
        } catch (Exception e) {
            return false;
        }
    }

    private static boolean isBlockedIpv6Transition(byte[] b) {
        int b0 = b[0] & 0xff;
        int b1 = b[1] & 0xff;
        int b2 = b[2] & 0xff;
        int b3 = b[3] & 0xff;
        if (b0 == 0x00 && b1 == 0x64 && b2 == 0xff && b3 == 0x9b) {
            boolean wellKnown = true;
            for (int i = 4; i < 12; i++) {
                if (b[i] != 0) {
                    wellKnown = false;
                    break;
                }
            }
            if (wellKnown || ((b[4] & 0xff) == 0x00 && (b[5] & 0xff) == 0x01)) {
                return true;
            }
        }
        if ((b0 == 0x20 && b1 == 0x02) || (b0 == 0x20 && b1 == 0x01 && b2 == 0x00 && b3 == 0x00)) {
            return true;
        }
        for (int i = 0; i < 12; i++) {
            if (b[i] != 0) {
                return false;
            }
        }
        return true;
    }
}
