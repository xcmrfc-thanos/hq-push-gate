package com.hqpush.flink.serde;

import com.google.protobuf.Descriptors;
import com.google.protobuf.Message;
import org.apache.kafka.common.header.Header;
import org.apache.kafka.common.header.Headers;
import org.apache.kafka.common.header.internals.RecordHeaders;

import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.util.Locale;

/** Kafka trace 头读取/生成：兼容自研 x-trace-id 与 W3C traceparent（ADR-045）。 */
public final class TraceHeaders {

    public static final String X_TRACE_ID = "x-trace-id";
    public static final String TRACEPARENT = "traceparent";
    private static final SecureRandom RNG = new SecureRandom();

    private TraceHeaders() {}

    /** 从 Kafka headers 提取 trace_id：优先 x-trace-id，其次 W3C traceparent 的 trace-id 段。 */
    public static String extract(Headers headers) {
        if (headers == null) {
            return "";
        }
        for (Header h : headers) {
            if (h.key() != null && h.key().equalsIgnoreCase(X_TRACE_ID) && h.value() != null) {
                String v = new String(h.value(), StandardCharsets.UTF_8).trim();
                if (!v.isEmpty()) {
                    return v;
                }
            }
        }
        for (Header h : headers) {
            if (h.key() != null && h.key().equalsIgnoreCase(TRACEPARENT) && h.value() != null) {
                String v = new String(h.value(), StandardCharsets.UTF_8).trim();
                String[] parts = v.split("-");
                if (parts.length == 4 && parts[1].length() == 32 && parts[1].matches("[0-9a-fA-F]{32}")) {
                    return parts[1].toLowerCase(Locale.ROOT);
                }
            }
        }
        return "";
    }

    /** 读取 protobuf 消息的 trace_id 字段（字段不存在/为空返回空串）。 */
    public static String messageTraceId(Message msg) {
        Descriptors.FieldDescriptor fd = msg.getDescriptorForType().findFieldByName("trace_id");
        if (fd == null) {
            return "";
        }
        Object v = msg.getField(fd);
        return v == null ? "" : String.valueOf(v).trim();
    }

    /** 将 trace_id 写入 protobuf 消息（通过 toBuilder + FieldDescriptor，不改生成类）。 */
    @SuppressWarnings("unchecked")
    public static <T extends Message> T attachTrace(T msg, String traceId) {
        if (traceId == null || traceId.isEmpty()) {
            return msg;
        }
        Descriptors.FieldDescriptor fd = msg.getDescriptorForType().findFieldByName("trace_id");
        if (fd == null) {
            return msg;
        }
        Message.Builder b = msg.toBuilder();
        b.setField(fd, traceId);
        return (T) b.build();
    }

    /** 输出 Kafka headers：同时携带 x-trace-id 与 W3C traceparent（32 位 trace-id）。 */
    public static Headers toHeaders(String traceId) {
        RecordHeaders headers = new RecordHeaders();
        if (traceId == null || traceId.isBlank()) {
            return headers;
        }
        String id = traceId.trim();
        headers.add(X_TRACE_ID, id.getBytes(StandardCharsets.UTF_8));
        String tpTrace = normalizeTraceId(id);
        byte[] span = new byte[8];
        RNG.nextBytes(span);
        StringBuilder spanHex = new StringBuilder(16);
        for (byte b : span) {
            spanHex.append(String.format("%02x", b));
        }
        headers.add(TRACEPARENT,
                ("00-" + tpTrace + "-" + spanHex + "-01").getBytes(StandardCharsets.UTF_8));
        return headers;
    }

    /** 归一化为 32 位小写 hex trace-id（W3C traceparent 要求）：过滤非 hex、左侧补零。 */
    static String normalizeTraceId(String id) {
        StringBuilder hex = new StringBuilder(32);
        for (int i = 0; i < id.length() && hex.length() < 32; i++) {
            char c = id.charAt(i);
            if (Character.digit(c, 16) >= 0) {
                hex.append(Character.toLowerCase(c));
            }
        }
        while (hex.length() < 32) {
            hex.insert(0, '0');
        }
        return hex.toString();
    }

    public static Headers fromMessage(Message msg) {
        return toHeaders(messageTraceId(msg));
    }
}
