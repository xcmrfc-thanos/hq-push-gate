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
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Kafka headers ↔ protobuf trace_id ↔ sink headers 透传单元测试（ADR-045）。 */
class TraceHeadersTest {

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
    void extractsXTraceIdCaseInsensitive() {
        RecordHeaders h = new RecordHeaders();
        h.add("X-Trace-Id", "abc123".getBytes(StandardCharsets.UTF_8));
        assertEquals("abc123", TraceHeaders.extract(h));
    }

    @Test
    void extractsTraceparentFallback() {
        RecordHeaders h = new RecordHeaders();
        h.add("traceparent", "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
                .getBytes(StandardCharsets.UTF_8));
        assertEquals("0123456789abcdef0123456789abcdef", TraceHeaders.extract(h));
    }

    @Test
    void rejectsMalformedTraceparent() {
        RecordHeaders h = new RecordHeaders();
        h.add("traceparent", "00-not-hex-01".getBytes(StandardCharsets.UTF_8));
        assertEquals("", TraceHeaders.extract(h));
    }

    @Test
    void attachTraceAndEmitHeaders() {
        Tick withTrace = TraceHeaders.attachTrace(tick(null), "0123456789abcdef0123456789abcdef");
        assertEquals("0123456789abcdef0123456789abcdef", withTrace.getTraceId());

        Headers headers = TraceHeaders.fromMessage(withTrace);
        Header xt = headers.lastHeader(TraceHeaders.X_TRACE_ID);
        Header tp = headers.lastHeader(TraceHeaders.TRACEPARENT);
        assertNotNull(xt);
        assertNotNull(tp);
        assertEquals("0123456789abcdef0123456789abcdef",
                new String(xt.value(), StandardCharsets.UTF_8));
        assertTrue(new String(tp.value(), StandardCharsets.UTF_8)
                .startsWith("00-0123456789abcdef0123456789abcdef-"));
    }

    @Test
    void shortTraceIdIsNormalizedForTraceparent() {
        Headers headers = TraceHeaders.toHeaders("abc123");
        String tp = new String(headers.lastHeader(TraceHeaders.TRACEPARENT).value(), StandardCharsets.UTF_8);
        assertTrue(tp.startsWith("00-00000000000000000000000000abc123-"));
    }

    @Test
    void protoDeserializerInjectsHeaderTrace() throws Exception {
        ProtoDeserializer<Tick> d = new ProtoDeserializer<>(Tick.parser(), Tick.class);
        RecordHeaders headers = new RecordHeaders();
        headers.add("x-trace-id", "fedcba9876543210fedcba9876543210".getBytes(StandardCharsets.UTF_8));
        ConsumerRecord<byte[], byte[]> rec = new ConsumerRecord<>(
                "tick_raw", 0, 0L, 0L, TimestampType.CREATE_TIME, 0, 0,
                null, tick("").toByteArray(), headers, Optional.empty());
        List<Tick> out = new ArrayList<>();
        d.deserialize(rec, new Collector<Tick>() {
            @Override
            public void collect(Tick record) {
                out.add(record);
            }

            @Override
            public void close() {
            }
        });
        assertEquals(1, out.size());
        assertEquals("fedcba9876543210fedcba9876543210", out.get(0).getTraceId());
    }

    @Test
    void recordSerializerWritesKeyValueAndTraceHeaders() {
        ProtoKafkaRecordSerializer<Tick> s = new ProtoKafkaRecordSerializer<>("tick_raw", Tick::getSymbol);
        ProducerRecord<byte[], byte[]> rec = s.serialize(tick("0123456789abcdef0123456789abcdef"), null, null);
        assertEquals("tick_raw", rec.topic());
        assertEquals("600519", new String(rec.key(), StandardCharsets.UTF_8));
        assertEquals("0123456789abcdef0123456789abcdef",
                new String(rec.headers().lastHeader(TraceHeaders.X_TRACE_ID).value(), StandardCharsets.UTF_8));
        assertNotNull(rec.headers().lastHeader(TraceHeaders.TRACEPARENT));
    }
}
