package com.hqpush.flink.serde;

import com.google.protobuf.Message;
import org.apache.flink.connector.kafka.sink.KafkaRecordSerializationSchema;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.kafka.common.header.Header;

import java.io.Serializable;
import java.nio.charset.StandardCharsets;

/** Kafka protobuf edge serializer：写 key/value，并把消息 trace_id 写回 x-trace-id 与 traceparent header。 */
public class ProtoKafkaRecordSerializer<T extends Message> implements KafkaRecordSerializationSchema<T> {

    @FunctionalInterface
    public interface KeyFn<T> extends Serializable {
        String key(T value);
    }

    private final String topic;
    private final KeyFn<T> keyFn;

    public ProtoKafkaRecordSerializer(String topic, KeyFn<T> keyFn) {
        this.topic = topic;
        this.keyFn = keyFn;
    }

    @Override
    public ProducerRecord<byte[], byte[]> serialize(T element, KafkaSinkContext context, Long timestamp) {
        String key = keyFn.key(element);
        ProducerRecord<byte[], byte[]> rec = new ProducerRecord<>(
                topic,
                key == null ? null : key.getBytes(StandardCharsets.UTF_8),
                element.toByteArray());
        for (Header h : TraceHeaders.fromMessage(element)) {
            rec.headers().add(h);
        }
        return rec;
    }
}
