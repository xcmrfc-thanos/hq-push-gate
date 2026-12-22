package com.hqpush.biz.application;

import java.net.InetAddress;
import java.net.URI;
import java.util.Locale;

/** 出站 URL 校验（契约 K4 / docs/11 §7.2）：仅 https，拒绝 userinfo、内网/回环/CGNAT/云元数据/保留地址。 */
final class SafeUrlValidator {

    private SafeUrlValidator() {
    }

    static String validateHttpsUrl(String raw, int maxLen) {
        if (raw == null || raw.isBlank()) {
            throw new RuleService.BadRequestException("url required");
        }
        String url = raw.trim();
        if (url.length() > maxLen) {
            throw new RuleService.BadRequestException("url too long (max " + maxLen + ")");
        }
        URI uri;
        try {
            uri = new URI(url);
        } catch (Exception e) {
            throw new RuleService.BadRequestException("invalid url");
        }
        if (!"https".equalsIgnoreCase(uri.getScheme())) {
            throw new RuleService.BadRequestException("url must start with https://");
        }
        if (uri.getRawUserInfo() != null || uri.getUserInfo() != null) {
            throw new RuleService.BadRequestException("url userinfo rejected");
        }
        if (uri.getHost() == null || uri.getHost().isBlank()) {
            throw new RuleService.BadRequestException("url host required");
        }
        String host = uri.getHost().trim().toLowerCase(Locale.ROOT);
        if (host.startsWith("[") && host.endsWith("]")) {
            host = host.substring(1, host.length() - 1);
        }
        if (host.endsWith(".")) {
            host = host.substring(0, host.length() - 1);
        }
        if (host.isEmpty() || "localhost".equals(host) || host.endsWith(".localhost")
                || host.endsWith(".local") || host.endsWith(".internal")) {
            throw new RuleService.BadRequestException("url host rejected");
        }
        if (host.contains(":")) {
            if (host.contains("%") || !isPublicIpv6(host)) {
                throw new RuleService.BadRequestException("url private/reserved address rejected");
            }
        } else if (looksLikeIpLiteralOrVariant(host)) {
            byte[] ipv4 = parseStrictIpv4(host);
            if (ipv4 == null || !isPublicIpv4(ipv4)) {
                throw new RuleService.BadRequestException("url private/reserved address rejected");
            }
        }
        return url;
    }

    /** 识别 IPv4 字面量及 inet_aton 变形（十进制整数/十六进制/八进制/少段）；域名不在此列。 */
    private static boolean looksLikeIpLiteralOrVariant(String host) {
        String[] labels = host.split("\\.", -1);
        boolean allNumericish = true;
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
                allNumericish = false;
                break;
            }
        }
        return allNumericish;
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

    /** 严格十进制四段 IPv4；拒绝少段、前导零（八进制变形）、越界。 */
    private static byte[] parseStrictIpv4(String host) {
        String[] parts = host.split("\\.", -1);
        if (parts.length != 4) {
            return null;
        }
        byte[] out = new byte[4];
        for (int i = 0; i < 4; i++) {
            String p = parts[i];
            if (p.isEmpty() || p.length() > 3) {
                return null;
            }
            if (p.length() > 1 && p.charAt(0) == '0') {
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
        if (a0 == 100 && a1 >= 64 && a1 <= 127) { // CGNAT 100.64.0.0/10（含阿里云元数据 100.100.100.200）
            return false;
        }
        if (a0 == 169 && a1 == 254) { // 链路本地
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
        if (a0 == 198 && (a1 == 18 || a1 == 19)) {
            return false;
        }
        return true;
    }

    private static boolean isPublicIpv6(String host) {
        try {
            InetAddress addr = InetAddress.getByName(host);
            if (addr.isAnyLocalAddress() || addr.isLoopbackAddress() || addr.isLinkLocalAddress()
                    || addr.isSiteLocalAddress() || addr.isMulticastAddress()) {
                return false;
            }
            byte[] b = addr.getAddress();
            if (b.length == 16) {
                int first = b[0] & 0xff;
                if ((first & 0xfe) == 0xfc) { // fc00::/7 唯一本地地址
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
                    byte[] v4 = new byte[]{b[12], b[13], b[14], b[15]};
                    return isPublicIpv4(v4);
                }
            }
            return b.length == 16;
        } catch (Exception e) {
            return false;
        }
    }
}
