package com.hqpush.flink.serde;

import com.google.protobuf.Message;
import org.apache.flink.connector.kafka.sink.KafkaRecordSerializationSchema;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.kafka.common.header.Header;

import java.io.Serializable;
import java.nio.charset.StandardCharsets;

/**
 * Kafka Protobuf 记录序列化器：写出 key/value，并将消息 {@code trace_id} 以标准 W3C
 * {@code traceparent} header 向下游传播（参见 {@code docs/architecture/07-adr.md}）。
 */
public class ProtoKafkaRecordSerializer<T extends Message> implements KafkaRecordSerializationSchema<T> {

    private static final long serialVersionUID = 1L;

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
