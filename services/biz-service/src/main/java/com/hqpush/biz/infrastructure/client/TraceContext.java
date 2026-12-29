package com.hqpush.biz.infrastructure.client;

import org.slf4j.MDC;

import java.security.SecureRandom;
import java.util.HexFormat;
import java.util.Locale;

/**
 * 纯 W3C {@code traceparent} 链路上下文工具（统一标准链路传播）。
 *
 * <p>严格校验版本（{@code 00}）、32 位十六进制非全零 {@code trace-id}、16 位十六进制非全零
 * {@code parent-id} 与 2 位十六进制 {@code flags}；非法或全零输入均被拒绝并生成新链路。</p>
 */
public final class TraceContext {

    public static final String HEADER_TRACEPARENT = "traceparent";
    public static final String MDC_TRACE_ID = "trace_id";
    public static final String MDC_SPAN_ID = "span_id";
    public static final String MDC_TRACEPARENT = "traceparent";

    private static final String ZERO_TRACE_ID = "0".repeat(32);
    private static final String ZERO_SPAN_ID = "0".repeat(16);
    private static final SecureRandom RNG = new SecureRandom();
    private static final HexFormat HEX = HexFormat.of();

    public record SpanContext(String traceId, String spanId, String flags) {
        public String toTraceparent() {
            return "00-" + traceId + "-" + spanId + "-" + flags;
        }
    }

    private TraceContext() {
    }

    /** 解析入站 W3C {@code traceparent}；格式非法、非 hex 或全零时返回 {@code null}。 */
    public static SpanContext parseTraceparent(String raw) {
        if (raw == null || raw.isBlank()) {
            return null;
        }
        String[] parts = raw.trim().split("-");
        if (parts.length != 4) {
            return null;
        }
        String version = parts[0].toLowerCase(Locale.ROOT);
        String traceId = parts[1].toLowerCase(Locale.ROOT);
        String parentId = parts[2].toLowerCase(Locale.ROOT);
        String flags = parts[3].toLowerCase(Locale.ROOT);
        if (!"00".equals(version)) {
            return null;
        }
        if (!isLowerHex(traceId, 32) || ZERO_TRACE_ID.equals(traceId)) {
            return null;
        }
        if (!isLowerHex(parentId, 16) || ZERO_SPAN_ID.equals(parentId)) {
            return null;
        }
        if (!isLowerHex(flags, 2)) {
            return null;
        }
        return new SpanContext(traceId, parentId, flags);
    }

    /** 构造或续接当前请求链路：入站有效则保留 {@code traceId}/{@code flags} 并生成新 {@code spanId}，否则新建根链路。 */
    public static SpanContext fromInbound(String inboundTraceparent) {
        SpanContext parsed = parseTraceparent(inboundTraceparent);
        String spanId = randomNonZeroHex(8);
        if (parsed == null) {
            return new SpanContext(randomNonZeroHex(16), spanId, "01");
        }
        return new SpanContext(parsed.traceId(), spanId, parsed.flags());
    }

    /** 读取当前线程 MDC，生成出站下游调用用的 {@code traceparent}（无 MDC 时返回 {@code null}）。 */
    public static String outboundTraceparent() {
        String traceId = MDC.get(MDC_TRACE_ID);
        if (traceId == null || !isLowerHex(traceId, 32) || ZERO_TRACE_ID.equals(traceId)) {
            SpanContext parsed = parseTraceparent(MDC.get(MDC_TRACEPARENT));
            if (parsed == null) {
                return null;
            }
            traceId = parsed.traceId();
        }
        return "00-" + traceId + "-" + randomNonZeroHex(8) + "-01";
    }

    private static String randomNonZeroHex(int bytes) {
        byte[] buf = new byte[bytes];
        while (true) {
            RNG.nextBytes(buf);
            for (byte b : buf) {
                if (b != 0) {
                    return HEX.formatHex(buf);
                }
            }
        }
    }

    private static boolean isLowerHex(String s, int expectedLen) {
        if (s == null || s.length() != expectedLen) {
            return false;
        }
        for (int i = 0; i < expectedLen; i++) {
            char c = s.charAt(i);
            if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) {
                return false;
            }
        }
        return true;
    }
}
