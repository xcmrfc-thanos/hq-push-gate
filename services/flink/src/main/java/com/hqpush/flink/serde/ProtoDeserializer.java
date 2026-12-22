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
import java.util.concurrent.atomic.AtomicLong;

/** Kafka protobuf 值反序列化（坏消息返回 null 跳过；tick/规则可由重放与对账兜底）。
 *
 * 序列化注意（B18 联调实测修复）：protobuf 的 Parser 匿名类（Xxx$1）不可 Java 序列化，
 * 而 Flink 会把 DeserializationSchema 整体序列化进作业图——parser 必须 transient，
 * 运行时按消息类型的静态 PARSER 字段懒加载重建。 */
public class ProtoDeserializer<T extends Message> implements DeserializationSchema<T>, KafkaRecordDeserializationSchema<T> {

    private static final Logger LOG = LoggerFactory.getLogger(ProtoDeserializer.class);
    /** 解析失败的畸形消息累计计数（可观测指标，tombstone 不计入）。 */
    private static final AtomicLong MALFORMED_MESSAGES = new AtomicLong();

    private final Class<T> type;
    private transient volatile Parser<T> parser;

    public ProtoDeserializer(Parser<T> parser, Class<T> type) {
        this.type = type;
        this.parser = parser;
    }

    @Override
    public void open(DeserializationSchema.InitializationContext context) {
        // 显式覆写：DeserializationSchema 与 KafkaRecordDeserializationSchema 的 open 默认方法同名
    }

    private Parser<T> parser() {
        Parser<T> p = this.parser;
        if (p == null) {
            synchronized (this) {
                p = this.parser;
                if (p == null) {
                    try {
                        // 新 protoc 生成的消息类没有静态 PARSER 字段；getDefaultInstance()
                        // 是 protobuf 保证存在的 public static，getParserForType() 走 Message 接口。
                        @SuppressWarnings("unchecked")
                        T inst = (T) type.getMethod("getDefaultInstance").invoke(null);
                        @SuppressWarnings("unchecked")
                        Parser<T> parsed = (Parser<T>) inst.getParserForType();
                        this.parser = p = parsed;
                    } catch (ReflectiveOperationException e) {
                        throw new IllegalStateException("cannot obtain parser for " + type.getName(), e);
                    }
                }
            }
        }
        return p;
    }

    @Override
    public T deserialize(byte[] message) throws IOException {
        if (message == null) {
            return null; // tombstone：安全跳过，不抛 NPE，也不计为畸形消息
        }
        try {
            return parser().parseFrom(message);
        } catch (InvalidProtocolBufferException e) {
            long count = MALFORMED_MESSAGES.incrementAndGet();
            LOG.warn("malformed protobuf {} message skipped, totalMalformed={}", type.getName(), count, e);
            return null;
        }
    }

    /** 解析失败（畸形 protobuf）的累计计数，供测试与监控使用。 */
    public static long malformedMessageCount() {
        return MALFORMED_MESSAGES.get();
    }

    /** Kafka record 入口：解析 value 并把 headers 里的 trace_id（x-trace-id / traceparent）写入消息字段。 */
    @Override
    public void deserialize(ConsumerRecord<byte[], byte[]> record, Collector<T> out) throws IOException {
        if (record == null || record.value() == null) {
            return; // tombstone：Kafka compacted topic 删除标记，安全跳过不抛 NPE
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
        // 必须走 ProtoTypeSerializer，避免 TypeExtractor 对 protobuf 消息回退 Kryo（Java 21 兼容风险）
        return ProtoTypeSerializer.typeInformation(type);
    }

    @Override
    public boolean isEndOfStream(T nextElement) {
        return false;
    }
}
