package com.hqpush.flink.serde;

import com.hqpush.contract.hqv1.AlertEvent;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.Tick;
import org.apache.flink.api.common.typeutils.TypeSerializer;
import org.apache.flink.api.common.typeutils.TypeSerializerSchemaCompatibility;
import org.apache.flink.api.common.typeutils.TypeSerializerSnapshot;
import org.apache.flink.core.memory.DataInputDeserializer;
import org.apache.flink.core.memory.DataOutputSerializer;
import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** {@link ProtoTypeSerializer} 序列化与 Flink 2.3.1 快照兼容性单测。 */
class ProtoTypeSerializerTest {

    private static Tick tick() {
        return Tick.newBuilder()
                .setMarket(Market.A_SHARE)
                .setSymbol("600519")
                .setTimestampMs(1788505081000L)
                .setLastPrice(10.5)
                .setTraceId("0123456789abcdef0123456789abcdef")
                .build();
    }

    @Test
    void roundTripsProtobufMessage() throws Exception {
        TypeSerializer<Tick> serializer = new ProtoTypeSerializer<>(Tick.class);
        DataOutputSerializer out = new DataOutputSerializer(64);
        serializer.serialize(tick(), out);
        Tick restored = serializer.deserialize(new DataInputDeserializer(out.getCopyOfBuffer()));
        assertEquals(tick(), restored);
        assertTrue(serializer.isImmutableType());
        assertEquals(serializer, serializer.duplicate());
        assertSame(Tick.getDefaultInstance(), serializer.createInstance());
    }

    @Test
    void snapshotRoundTripRestoresSerializerAndCompatibility() throws Exception {
        ProtoTypeSerializer<Tick> serializer = new ProtoTypeSerializer<>(Tick.class);
        TypeSerializerSnapshot<Tick> snapshot = serializer.snapshotConfiguration();
        assertEquals(1, snapshot.getCurrentVersion());

        DataOutputSerializer out = new DataOutputSerializer(64);
        TypeSerializerSnapshot.writeVersionedSnapshot(out, snapshot);
        TypeSerializerSnapshot<Tick> restored = TypeSerializerSnapshot.readVersionedSnapshot(
                new DataInputDeserializer(out.getCopyOfBuffer()), getClass().getClassLoader());

        assertTrue(restored.equals(snapshot));
        assertEquals(serializer, restored.restoreSerializer());
        assertTrue(restored.resolveSchemaCompatibility(snapshot).isCompatibleAsIs());
        assertTrue(snapshot.resolveSchemaCompatibility(restored).isCompatibleAsIs());
    }

    @Test
    void snapshotIncompatibleWithDifferentMessageType() throws Exception {
        TypeSerializerSnapshot<Tick> tickSnapshot =
                new ProtoTypeSerializer<>(Tick.class).snapshotConfiguration();
        @SuppressWarnings("unchecked")
        TypeSerializerSnapshot<Tick> alertSnapshot = (TypeSerializerSnapshot<Tick>) (TypeSerializerSnapshot<?>)
                new ProtoTypeSerializer<>(AlertEvent.class).snapshotConfiguration();

        TypeSerializerSchemaCompatibility<Tick> compat =
                tickSnapshot.resolveSchemaCompatibility(alertSnapshot);
        assertTrue(compat.isIncompatible());
        assertFalse(compat.isCompatibleAsIs());
    }
}
