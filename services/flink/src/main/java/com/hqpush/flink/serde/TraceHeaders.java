package com.hqpush.flink.serde;

import com.google.protobuf.Descriptors;
import com.google.protobuf.Message;
import org.apache.kafka.common.header.Header;
import org.apache.kafka.common.header.Headers;
import org.apache.kafka.common.header.internals.RecordHeaders;

import java.nio.charset.StandardCharsets;
import java.util.HexFormat;
import java.util.Optional;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ThreadLocalRandom;

/**
 * Kafka 链路追踪头编解码器：严格遵循 W3C {@code traceparent} 规范（参见
 * {@code docs/architecture/07-adr.md} 与 {@code docs/ops/observability/logging-json.md}）。
 *
 * <p>热路径零正则/零 {@code split} 固定偏移解析、缓存 Protobuf {@code trace_id} 字段描述符、
 * 使用 {@link ThreadLocalRandom} 与 {@link HexFormat} 生成无锁 span-id。</p>
 */
public final class TraceHeaders {

    public static final String TRACEPARENT = "traceparent";

    private static final int TRACEPARENT_LEN = 55; // 2 + 1 + 32 + 1 + 16 + 1 + 2
    private static final HexFormat HEX = HexFormat.of();
    private static final ConcurrentHashMap<Descriptors.Descriptor, Optional<Descriptors.FieldDescriptor>>
            TRACE_FIELD_CACHE = new ConcurrentHashMap<>();

    private TraceHeaders() {
    }

    /** 从 Kafka headers 提取合法 W3C {@code traceparent} 的 32 位小写十六进制 trace-id。 */
    public static String extract(Headers headers) {
        if (headers == null) {
            return "";
        }
        for (Header h : headers) {
            if (h.key() != null && h.key().equalsIgnoreCase(TRACEPARENT) && h.value() != null) {
                String traceId = parseTraceparent(new String(h.value(), StandardCharsets.UTF_8));
                if (!traceId.isEmpty()) {
                    return traceId;
                }
            }
        }
        return "";
    }

    /** 读取 Protobuf 消息的 {@code trace_id} 字段（字段不存在或为空时返回空串）。 */
    public static String messageTraceId(Message msg) {
        Descriptors.FieldDescriptor fd = traceField(msg);
        if (fd == null) {
            return "";
        }
        Object v = msg.getField(fd);
        return v == null ? "" : String.valueOf(v).trim();
    }

    /** 将校验后的 32 位小写十六进制 {@code trace_id} 写入 Protobuf 消息。 */
    @SuppressWarnings("unchecked")
    public static <T extends Message> T attachTrace(T msg, String traceId) {
        String sanitized = sanitizeTraceId(traceId);
        if (sanitized.isEmpty()) {
            return msg;
        }
        Descriptors.FieldDescriptor fd = traceField(msg);
        if (fd == null) {
            return msg;
        }
        Message.Builder b = msg.toBuilder();
        b.setField(fd, sanitized);
        return (T) b.build();
    }

    /**
     * 构造仅包含标准 W3C {@code traceparent} 的 Kafka headers。
     *
     * <p>若输入为空、含非十六进制字符、超长或全零，则返回空 headers，不发出非法头。</p>
     */
    public static Headers toHeaders(String traceId) {
        RecordHeaders headers = new RecordHeaders();
        String tpTrace = sanitizeTraceId(traceId);
        if (tpTrace.isEmpty()) {
            return headers;
        }
        headers.add(TRACEPARENT,
                ("00-" + tpTrace + "-" + randomSpanId() + "-01").getBytes(StandardCharsets.UTF_8));
        return headers;
    }

    /** 从 Protobuf 消息提取 {@code trace_id} 并编码为标准 W3C {@code traceparent} headers。 */
    public static Headers fromMessage(Message msg) {
        return toHeaders(messageTraceId(msg));
    }

    /**
     * 校验并归一化 trace-id 为 32 位小写十六进制字符串：
     * 仅接受 1~32 位纯十六进制且非全零输入，其余（非 hex、超长、全零）一律拒绝返回空串。
     */
    static String sanitizeTraceId(String id) {
        if (id == null || id.isBlank()) {
            return "";
        }
        String trimmed = id.trim();
        int len = trimmed.length();
        if (len > 32) {
            return "";
        }
        char[] out = new char[32];
        int pad = 32 - len;
        for (int i = 0; i < pad; i++) {
            out[i] = '0';
        }
        boolean nonZero = false;
        for (int i = 0; i < len; i++) {
            char c = trimmed.charAt(i);
            int d = hexDigit(c);
            if (d < 0) {
                return "";
            }
            if (d != 0) {
                nonZero = true;
            }
            out[pad + i] = toLowerAscii(c);
        }
        return nonZero ? new String(out) : "";
    }

    /** 固定偏移解析 W3C {@code traceparent}（格式 {@code vv-32hex-16hex-ff}，总长 55，零 {@code split}）。 */
    private static String parseTraceparent(String raw) {
        if (raw == null) {
            return "";
        }
        int start = 0;
        int end = raw.length();
        while (start < end && raw.charAt(start) <= ' ') {
            start++;
        }
        while (end > start && raw.charAt(end - 1) <= ' ') {
            end--;
        }
        if (end - start != TRACEPARENT_LEN) {
            return "";
        }
        if (raw.charAt(start + 2) != '-' || raw.charAt(start + 35) != '-' || raw.charAt(start + 52) != '-') {
            return "";
        }
        int v0 = hexDigit(raw.charAt(start));
        int v1 = hexDigit(raw.charAt(start + 1));
        if (v0 < 0 || v1 < 0 || (v0 == 15 && v1 == 15)) {
            return "";
        }
        char[] traceChars = new char[32];
        boolean traceNonZero = false;
        for (int i = 0; i < 32; i++) {
            char c = raw.charAt(start + 3 + i);
            int d = hexDigit(c);
            if (d < 0) {
                return "";
            }
            if (d != 0) {
                traceNonZero = true;
            }
            traceChars[i] = toLowerAscii(c);
        }
        if (!traceNonZero) {
            return "";
        }
        boolean spanNonZero = false;
        for (int i = 0; i < 16; i++) {
            int d = hexDigit(raw.charAt(start + 36 + i));
            if (d < 0) {
                return "";
            }
            if (d != 0) {
                spanNonZero = true;
            }
        }
        if (!spanNonZero) {
            return "";
        }
        if (hexDigit(raw.charAt(start + 53)) < 0 || hexDigit(raw.charAt(start + 54)) < 0) {
            return "";
        }
        return new String(traceChars);
    }

    private static Descriptors.FieldDescriptor traceField(Message msg) {
        Descriptors.Descriptor descriptor = msg.getDescriptorForType();
        return TRACE_FIELD_CACHE.computeIfAbsent(descriptor,
                d -> Optional.ofNullable(d.findFieldByName("trace_id"))).orElse(null);
    }

    private static int hexDigit(char c) {
        if (c >= '0' && c <= '9') {
            return c - '0';
        }
        if (c >= 'a' && c <= 'f') {
            return c - 'a' + 10;
        }
        if (c >= 'A' && c <= 'F') {
            return c - 'A' + 10;
        }
        return -1;
    }

    private static char toLowerAscii(char c) {
        return (c >= 'A' && c <= 'F') ? (char) (c + 32) : c;
    }

    private static String randomSpanId() {
        long span = ThreadLocalRandom.current().nextLong();
        if (span == 0L) {
            span = 1L;
        }
        return HEX.toHexDigits(span);
    }
}
