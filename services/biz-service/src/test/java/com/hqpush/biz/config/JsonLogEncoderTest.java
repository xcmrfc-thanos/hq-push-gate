package com.hqpush.biz.config;

import ch.qos.logback.classic.Level;
import ch.qos.logback.classic.Logger;
import ch.qos.logback.classic.LoggerContext;
import ch.qos.logback.classic.spi.LoggingEvent;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.junit.jupiter.api.Test;

import java.nio.charset.StandardCharsets;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;

/** JSON 日志编码器：单行合法 JSON + MDC trace_id + 异常栈。 */
class JsonLogEncoderTest {

    private static final ObjectMapper OM = new ObjectMapper();

    @Test
    void emitsSingleLineJsonWithTraceIdAndException() throws Exception {
        JsonLogEncoder encoder = new JsonLogEncoder();
        LoggerContext ctx = new LoggerContext();
        Logger logger = ctx.getLogger("com.hqpush.biz.JsonLogEncoderTest");

        LoggingEvent info = new LoggingEvent("com.hqpush.biz.JsonLogEncoderTest", logger, Level.INFO,
                "bind phone updated userId={} phone={}", null, new Object[]{"uid-1", "138****8000"});
        info.setTimeStamp(System.currentTimeMillis());
        info.setMDCPropertyMap(Map.of("trace_id", "0123456789abcdef"));
        String line1 = new String(encoder.encode(info), StandardCharsets.UTF_8).trim();

        LoggingEvent error = new LoggingEvent("com.hqpush.biz.JsonLogEncoderTest", logger, Level.ERROR,
                "failed op", new IllegalStateException("boom"), null);
        error.setTimeStamp(System.currentTimeMillis());
        error.setMDCPropertyMap(Map.of("trace_id", "0123456789abcdef"));
        String line2 = new String(encoder.encode(error), StandardCharsets.UTF_8).trim();

        assertFalse(line1.contains("\n"), "JSON 日志必须单行");
        JsonNode first = OM.readTree(line1);
        assertEquals("INFO", first.path("level").asText());
        assertEquals("0123456789abcdef", first.path("trace_id").asText());
        assertTrue(first.path("message").asText().contains("userId=uid-1"));
        assertTrue(first.has("@timestamp"));
        assertEquals("com.hqpush.biz.JsonLogEncoderTest", first.path("logger").asText());

        JsonNode second = OM.readTree(line2);
        assertEquals("ERROR", second.path("level").asText());
        assertEquals("0123456789abcdef", second.path("trace_id").asText());
        assertTrue(second.path("exception").asText().contains("boom"));
    }
}
