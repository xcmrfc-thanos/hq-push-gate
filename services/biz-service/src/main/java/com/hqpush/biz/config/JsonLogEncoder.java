package com.hqpush.biz.config;

import ch.qos.logback.classic.spi.ILoggingEvent;
import ch.qos.logback.classic.spi.ThrowableProxyUtil;
import ch.qos.logback.core.encoder.EncoderBase;
import com.fasterxml.jackson.databind.ObjectMapper;

import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.Map;

/**
 * 结构化 JSON 日志编码器（参见 {@code docs/ops/observability/logging-json.md}）。
 *
 * <p>每行输出一条 JSON 记录，自动提取 MDC 中的 {@code trace_id}/{@code span_id} 字段。</p>
 */
public class JsonLogEncoder extends EncoderBase<ILoggingEvent> {

    private final ObjectMapper objectMapper;

    /** Logback 通过反射无参构造时使用。 */
    public JsonLogEncoder() {
        this(Jackson2Config.sharedObjectMapper());
    }

    public JsonLogEncoder(ObjectMapper objectMapper) {
        this.objectMapper = objectMapper;
    }

    @Override
    public byte[] encode(ILoggingEvent event) {
        Map<String, Object> line = new LinkedHashMap<>();
        line.put("@timestamp", Instant.ofEpochMilli(event.getTimeStamp()).toString());
        line.put("level", event.getLevel() == null ? "INFO" : event.getLevel().toString());
        line.put("logger", event.getLoggerName());
        line.put("thread", event.getThreadName());
        line.put("message", event.getFormattedMessage());
        Map<String, String> mdc = event.getMDCPropertyMap();
        if (mdc != null && !mdc.isEmpty()) {
            String traceId = mdc.get("trace_id");
            if (traceId != null && !traceId.isBlank()) {
                line.put("trace_id", traceId);
            }
            String spanId = mdc.get("span_id");
            if (spanId != null && !spanId.isBlank()) {
                line.put("span_id", spanId);
            }
            Map<String, String> rest = new LinkedHashMap<>();
            mdc.forEach((k, v) -> {
                if (!"trace_id".equals(k) && !"span_id".equals(k)) {
                    rest.put(k, v);
                }
            });
            if (!rest.isEmpty()) {
                line.put("mdc", rest);
            }
        }
        if (event.getThrowableProxy() != null) {
            line.put("exception", ThrowableProxyUtil.asString(event.getThrowableProxy()));
        }
        try {
            return (objectMapper.writeValueAsString(line) + "\n").getBytes(StandardCharsets.UTF_8);
        } catch (Exception e) {
            String fallback = "{\"@timestamp\":\"" + line.get("@timestamp") + "\",\"level\":\"" + line.get("level")
                    + "\",\"logger\":\"" + line.get("logger") + "\",\"message\":\"log encoding failed\"}\n";
            return fallback.getBytes(StandardCharsets.UTF_8);
        }
    }

    @Override
    public byte[] headerBytes() {
        return null;
    }

    @Override
    public byte[] footerBytes() {
        return null;
    }
}
