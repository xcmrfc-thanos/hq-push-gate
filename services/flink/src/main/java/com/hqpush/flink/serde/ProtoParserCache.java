package com.hqpush.flink.serde;

import com.google.protobuf.Message;
import com.google.protobuf.Parser;

import java.util.Objects;
import java.util.concurrent.ConcurrentHashMap;

/**
 * Protobuf {@link Parser} 与默认实例享元缓存（Flyweight 模式）。
 *
 * <p>Protobuf 生成的 {@code Parser} 匿名类不可 Java 序列化；Flink 算子反序列化后通过本缓存
 * 按消息类懒加载并复用同一不可变 {@link Parser} 与默认实例，避免重复反射开销。</p>
 */
public final class ProtoParserCache {

    private static final ConcurrentHashMap<Class<?>, Message> DEFAULT_INSTANCES =
            new ConcurrentHashMap<>();
    private static final ConcurrentHashMap<Class<?>, Parser<?>> PARSERS =
            new ConcurrentHashMap<>();

    private ProtoParserCache() {
    }

    /** 获取指定 Protobuf 消息类型的不可变默认实例（进程内缓存）。 */
    @SuppressWarnings("unchecked")
    public static <T extends Message> T defaultInstance(Class<T> type) {
        Objects.requireNonNull(type, "type");
        return (T) DEFAULT_INSTANCES.computeIfAbsent(type, ProtoParserCache::resolveDefaultInstance);
    }

    /** 获取指定 Protobuf 消息类型的无状态 {@link Parser}（进程内缓存）。 */
    @SuppressWarnings("unchecked")
    public static <T extends Message> Parser<T> parser(Class<T> type) {
        Objects.requireNonNull(type, "type");
        return (Parser<T>) PARSERS.computeIfAbsent(type,
                cls -> defaultInstance((Class<T>) cls).getParserForType());
    }

    private static Message resolveDefaultInstance(Class<?> type) {
        try {
            return (Message) type.getMethod("getDefaultInstance").invoke(null);
        } catch (ReflectiveOperationException e) {
            throw new IllegalStateException("cannot obtain default instance for " + type.getName(), e);
        }
    }
}
