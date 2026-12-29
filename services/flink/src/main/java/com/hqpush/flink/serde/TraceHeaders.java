package com.hqpush.flink.serde;

import com.google.protobuf.Descriptors;
import com.google.protobuf.Message;
import org.apache.kafka.common.header.Header;
import org.apache.kafka.common.header.Headers;
import org.apache.kafka.common.header.internals.RecordHeaders;

import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.util.Locale;

/**
 * Kafka 链路追踪头编解码器：严格遵循 W3C {@code traceparent} 规范（参见
 * {@code docs/architecture/07-adr.md} 与 {@code docs/ops/observability/logging-json.md}）。
 *
 * <p>拒绝非法格式、非十六进制字符以及全零 trace-id / parent-id，不输出也不回退旧式自定义头。</p>
 */
public final class TraceHeaders {

    public static final String TRACEPARENT = "traceparent";

    private static final String ZERO_TRACE_ID = "00000000000000000000000000000000";
    private static final String ZERO_SPAN_ID = "0000000000000000";
    private static final SecureRandom RNG = new SecureRandom();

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
        Descriptors.FieldDescriptor fd = msg.getDescriptorForType().findFieldByName("trace_id");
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
        Descriptors.FieldDescriptor fd = msg.getDescriptorForType().findFieldByName("trace_id");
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
        StringBuilder hex = new StringBuilder(32);
        boolean nonZero = false;
        for (int i = 0; i < len; i++) {
            char c = trimmed.charAt(i);
            int d = Character.digit(c, 16);
            if (d < 0) {
                return "";
            }
            if (d != 0) {
                nonZero = true;
            }
            hex.append(Character.toLowerCase(c));
        }
        if (!nonZero) {
            return "";
        }
        if (hex.length() < 32) {
            return "0".repeat(32 - hex.length()) + hex;
        }
        return hex.toString();
    }

    private static String parseTraceparent(String raw) {
        if (raw == null || raw.isBlank()) {
            return "";
        }
        String[] parts = raw.trim().split("-");
        if (parts.length != 4) {
            return "";
        }
        if (!isHexOfLength(parts[0], 2) || "ff".equalsIgnoreCase(parts[0])) {
            return "";
        }
        if (!isHexOfLength(parts[1], 32)) {
            return "";
        }
        String traceId = parts[1].toLowerCase(Locale.ROOT);
        if (ZERO_TRACE_ID.equals(traceId)) {
            return "";
        }
        if (!isHexOfLength(parts[2], 16)) {
            return "";
        }
        if (ZERO_SPAN_ID.equals(parts[2].toLowerCase(Locale.ROOT))) {
            return "";
        }
        if (!isHexOfLength(parts[3], 2)) {
            return "";
        }
        return traceId;
    }

    private static boolean isHexOfLength(String s, int expectedLen) {
        if (s == null || s.length() != expectedLen) {
            return false;
        }
        for (int i = 0; i < expectedLen; i++) {
            if (Character.digit(s.charAt(i), 16) < 0) {
                return false;
            }
        }
        return true;
    }

    private static String randomSpanId() {
        byte[] span = new byte[8];
        RNG.nextBytes(span);
        boolean allZero = true;
        for (byte b : span) {
            if (b != 0) {
                allZero = false;
                break;
            }
        }
        if (allZero) {
            span[7] = 1;
        }
        StringBuilder hex = new StringBuilder(16);
        for (byte b : span) {
            hex.append(String.format("%02x", b));
        }
        return hex.toString();
    }
}
