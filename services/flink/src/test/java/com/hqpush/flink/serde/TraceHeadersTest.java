package com.hqpush.flink.serde;

import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.Tick;
import org.apache.flink.util.Collector;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.kafka.common.header.Header;
import org.apache.kafka.common.header.Headers;
import org.apache.kafka.common.header.internals.RecordHeaders;
import org.apache.kafka.common.record.TimestampType;
import org.junit.jupiter.api.Test;

import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.Optional;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** 纯 W3C {@code traceparent} Kafka headers 与 Protobuf {@code trace_id} 透传单元测试。 */
class TraceHeadersTest {

    private static final String VALID_TRACE = "0123456789abcdef0123456789abcdef";

    private static Tick tick(String traceId) {
        Tick.Builder b = Tick.newBuilder()
                .setMarket(Market.A_SHARE)
                .setSymbol("600519")
                .setTimestampMs(1788505081000L)
                .setLastPrice(10.0);
        if (traceId != null) {
            b.setTraceId(traceId);
        }
        return b.build();
    }

    @Test
    void extractsValidTraceparentCaseInsensitive() {
        RecordHeaders h = new RecordHeaders();
        h.add("TraceParent", ("00-" + VALID_TRACE.toUpperCase() + "-0123456789abcdef-01")
                .getBytes(StandardCharsets.UTF_8));
        assertEquals(VALID_TRACE, TraceHeaders.extract(h));
    }

    @Test
    void ignoresNonTraceparentCustomHeaders() {
        RecordHeaders h = new RecordHeaders();
        h.add("x-custom-trace", VALID_TRACE.getBytes(StandardCharsets.UTF_8));
        h.add("x-request-id", VALID_TRACE.getBytes(StandardCharsets.UTF_8));
        assertEquals("", TraceHeaders.extract(h));
    }

    @Test
    void rejectsMalformedAllZeroAndInvalidVersionTraceparent() {
        List<String> invalid = List.of(
                "00-not-hex-01",
                "00-00000000000000000000000000000000-0123456789abcdef-01",
                "00-" + VALID_TRACE + "-0000000000000000-01",
                "ff-" + VALID_TRACE + "-0123456789abcdef-01",
                "FF-" + VALID_TRACE + "-0123456789abcdef-01",
                "00-" + VALID_TRACE + "-0123456789abcdef-zz",
                "00_" + VALID_TRACE + "-0123456789abcdef-01",
                "00-" + VALID_TRACE + "-0123456789abcdef-01-extra"
        );
        for (String raw : invalid) {
            RecordHeaders h = new RecordHeaders();
            h.add(TraceHeaders.TRACEPARENT, raw.getBytes(StandardCharsets.UTF_8));
            assertEquals("", TraceHeaders.extract(h), "非法 traceparent 必须拒绝: " + raw);
        }
    }

    @Test
    void attachTraceAndEmitPureTraceparentOnly() {
        Tick withTrace = TraceHeaders.attachTrace(tick(null), VALID_TRACE);
        assertEquals(VALID_TRACE, withTrace.getTraceId());

        Headers headers = TraceHeaders.fromMessage(withTrace);
        Header tp = headers.lastHeader(TraceHeaders.TRACEPARENT);
        assertNotNull(tp);
        assertEquals(1, headers.toArray().length, "只允许输出标准 traceparent 头");
        String tpStr = new String(tp.value(), StandardCharsets.UTF_8);
        assertTrue(tpStr.matches("00-" + VALID_TRACE + "-[0-9a-f]{16}-01"));
        assertTrue(!tpStr.contains("-0000000000000000-"));
    }

    @Test
    void rejectsNonHexAllZeroAndOverlongTraceIdOnEmit() {
        for (String bad : List.of(
                "",
                "   ",
                "not-hex-xyz",
                "trace-rule-test",
                "00000000000000000000000000000000",
                "0000",
                VALID_TRACE + "00")) {
            Headers h = TraceHeaders.toHeaders(bad);
            assertNull(h.lastHeader(TraceHeaders.TRACEPARENT),
                    "非 hex/全零/超长 traceId 不得发出 traceparent: " + bad);
            assertEquals("", TraceHeaders.attachTrace(tick(null), bad).getTraceId());
        }
    }

    @Test
    void shortValidHexTraceIdIsLeftPaddedTo32Chars() {
        Headers headers = TraceHeaders.toHeaders("abc123");
        String tp = new String(headers.lastHeader(TraceHeaders.TRACEPARENT).value(),
                StandardCharsets.UTF_8);
        assertTrue(tp.startsWith("00-00000000000000000000000000abc123-"));
    }

    @Test
    void protoDeserializerInjectsTraceparentHeader() throws Exception {
        ProtoDeserializer<Tick> d = new ProtoDeserializer<>(Tick.class);
        RecordHeaders headers = new RecordHeaders();
        headers.add(TraceHeaders.TRACEPARENT,
                "00-fedcba9876543210fedcba9876543210-1234567890abcdef-01"
                        .getBytes(StandardCharsets.UTF_8));
        ConsumerRecord<byte[], byte[]> rec = new ConsumerRecord<>(
                "tick_raw", 0, 0L, 0L, TimestampType.CREATE_TIME, 0, 0,
                null, tick("").toByteArray(), headers, Optional.empty());
        List<Tick> out = new ArrayList<>();
        d.deserialize(rec, new Collector<>() {
            @Override public void collect(Tick record) { out.add(record); }
            @Override public void close() {}
        });
        assertEquals(1, out.size());
        assertEquals("fedcba9876543210fedcba9876543210", out.get(0).getTraceId());
    }

    @Test
    void recordSerializerWritesKeyValueAndPureTraceparentHeader() {
        ProtoKafkaRecordSerializer<Tick> s = new ProtoKafkaRecordSerializer<>("tick_raw", Tick::getSymbol);
        ProducerRecord<byte[], byte[]> rec = s.serialize(tick(VALID_TRACE), null, null);
        assertEquals("tick_raw", rec.topic());
        assertEquals("600519", new String(rec.key(), StandardCharsets.UTF_8));
        assertEquals(1, rec.headers().toArray().length);
        assertNotNull(rec.headers().lastHeader(TraceHeaders.TRACEPARENT));
    }
}
