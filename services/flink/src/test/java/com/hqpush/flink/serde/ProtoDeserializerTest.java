package com.hqpush.flink.serde;

import com.hqpush.contract.hqv1.Tick;
import org.apache.flink.util.Collector;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.junit.jupiter.api.Test;

import java.util.ArrayList;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** ProtoDeserializer tombstone 防护、畸形消息计数与显式 TypeInformation 回归测试。 */
class ProtoDeserializerTest {

    private static final class ListCollector<T> implements Collector<T> {
        final List<T> items = new ArrayList<>();

        @Override
        public void collect(T record) {
            items.add(record);
        }

        @Override
        public void close() {
        }
    }

    @Test
    void tombstoneNullValueIsSafelySkipped() throws Exception {
        ProtoDeserializer<Tick> deserializer = new ProtoDeserializer<>(Tick.parser(), Tick.class);
        long before = ProtoDeserializer.malformedMessageCount();

        ConsumerRecord<byte[], byte[]> record = new ConsumerRecord<>("tick_raw", 0, 0L, null, null);
        ListCollector<Tick> out = new ListCollector<>();
        deserializer.deserialize(record, out);

        assertTrue(out.items.isEmpty());
        assertNull(deserializer.deserialize((byte[]) null));
        assertEquals(before, ProtoDeserializer.malformedMessageCount(),
                "tombstone 不应计入畸形消息计数");
    }

    @Test
    void malformedMessageLogsWarnsAndIncrementsCounter() throws Exception {
        ProtoDeserializer<Tick> deserializer = new ProtoDeserializer<>(Tick.parser(), Tick.class);
        long before = ProtoDeserializer.malformedMessageCount();

        byte[] malformed = new byte[]{(byte) 0x0F}; // wire type 7 非法
        ConsumerRecord<byte[], byte[]> record =
                new ConsumerRecord<>("tick_raw", 0, 1L, null, malformed);
        ListCollector<Tick> out = new ListCollector<>();
        deserializer.deserialize(record, out);

        assertTrue(out.items.isEmpty());
        assertEquals(before + 1, ProtoDeserializer.malformedMessageCount());
    }

    @Test
    void producedTypeUsesProtoTypeSerializerNotKryoFallback() {
        ProtoDeserializer<Tick> deserializer = new ProtoDeserializer<>(Tick.parser(), Tick.class);
        assertTrue(deserializer.getProducedType() instanceof ProtoTypeSerializer.ProtoTypeInformation);
        assertFalse(deserializer.getProducedType().toString().startsWith("GenericTypeInfo"));
        assertNotNull(deserializer.getProducedType().createSerializer(null));
    }
}
