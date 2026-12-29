package com.hqpush.flink.serde;

import com.google.protobuf.InvalidProtocolBufferException;
import com.google.protobuf.Message;
import com.google.protobuf.Parser;
import org.apache.flink.api.common.serialization.DeserializationSchema;
import org.apache.flink.api.common.typeinfo.TypeInformation;
import org.apache.flink.connector.kafka.source.reader.deserializer.KafkaRecordDeserializationSchema;
import org.apache.flink.util.Collector;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.io.IOException;
import java.util.Objects;
import java.util.concurrent.atomic.AtomicLong;

/**
 * Kafka Protobuf 值反序列化器（畸形消息记录告警并跳过；tombstone 安全忽略）。
 *
 * <p>Protobuf {@code Parser} 不可 Java 序列化，运行期通过 {@link ProtoParserCache} 懒加载复用；
 * 消费记录时仅提取 W3C {@code traceparent} 头并写入消息 {@code trace_id} 字段。</p>
 */
public class ProtoDeserializer<T extends Message>
        implements DeserializationSchema<T>, KafkaRecordDeserializationSchema<T> {

    private static final long serialVersionUID = 1L;
    private static final Logger LOG = LoggerFactory.getLogger(ProtoDeserializer.class);
    /** 解析失败的畸形消息累计计数（tombstone 不计入）。 */
    private static final AtomicLong MALFORMED_MESSAGES = new AtomicLong();

    private final Class<T> type;
    private transient volatile Parser<T> parser;

    public ProtoDeserializer(Class<T> type) {
        this.type = Objects.requireNonNull(type, "type");
    }

    public ProtoDeserializer(Parser<T> parser, Class<T> type) {
        this.type = Objects.requireNonNull(type, "type");
        this.parser = parser;
    }

    @Override
    public void open(DeserializationSchema.InitializationContext context) {
        // 显式覆写：DeserializationSchema 与 KafkaRecordDeserializationSchema 的 open 默认方法同名
    }

    private Parser<T> parser() {
        Parser<T> p = this.parser;
        if (p == null) {
            p = ProtoParserCache.parser(type);
            this.parser = p;
        }
        return p;
    }

    @Override
    public T deserialize(byte[] message) throws IOException {
        if (message == null) {
            return null;
        }
        try {
            return parser().parseFrom(message);
        } catch (InvalidProtocolBufferException e) {
            long count = MALFORMED_MESSAGES.incrementAndGet();
            LOG.warn("malformed protobuf {} message skipped, totalMalformed={}",
                    type.getName(), count, e);
            return null;
        }
    }

    /** 解析失败（畸形 Protobuf）的累计计数，供测试与监控使用。 */
    public static long malformedMessageCount() {
        return MALFORMED_MESSAGES.get();
    }

    /** Kafka record 入口：解析 value 并把 W3C {@code traceparent} 中的 trace-id 写入消息字段。 */
    @Override
    public void deserialize(ConsumerRecord<byte[], byte[]> record, Collector<T> out) throws IOException {
        if (record == null || record.value() == null) {
            return;
        }
        T msg = deserialize(record.value());
        if (msg == null) {
            return;
        }
        String traceId = TraceHeaders.extract(record.headers());
        if (!traceId.isEmpty()) {
            msg = TraceHeaders.attachTrace(msg, traceId);
        }
        out.collect(msg);
    }

    @Override
    public TypeInformation<T> getProducedType() {
        return ProtoTypeSerializer.typeInformation(type);
    }

    @Override
    public boolean isEndOfStream(T nextElement) {
        return false;
    }
}
