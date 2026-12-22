package com.hqpush.flink.serde;

import com.google.protobuf.Message;
import com.google.protobuf.Parser;
import org.apache.flink.api.common.ExecutionConfig;
import org.apache.flink.api.common.serialization.SerializerConfig;
import org.apache.flink.api.common.typeinfo.TypeInformation;
import org.apache.flink.api.common.typeutils.TypeSerializer;
import org.apache.flink.api.common.typeutils.TypeSerializerSchemaCompatibility;
import org.apache.flink.api.common.typeutils.TypeSerializerSnapshot;
import org.apache.flink.core.memory.DataInputView;
import org.apache.flink.core.memory.DataOutputView;

import java.io.IOException;
import java.util.Objects;

/**
 * Protobuf {@link TypeSerializer}：直接基于 {@link Message#toByteArray()} 与
 * {@link Parser#parseFrom(byte[])}，避免 Flink 回退到 Kryo 反射序列化 protobuf 消息。
 *
 * <p>Parser 匿名类不可 Java 序列化，运行期按消息类静态 getDefaultInstance() 懒重建（同
 * {@link ProtoDeserializer} 的 B18 修复口径）。</p>
 */
public class ProtoTypeSerializer<T extends Message> extends TypeSerializer<T> {

    private static final long serialVersionUID = 1L;

    private final Class<T> type;
    private transient volatile Parser<T> parser;

    public ProtoTypeSerializer(Class<T> type) {
        this.type = Objects.requireNonNull(type, "type");
    }

    public ProtoTypeSerializer(Class<T> type, Parser<T> parser) {
        this.type = Objects.requireNonNull(type, "type");
        this.parser = parser;
    }

    /** 构造使用本序列化器的 TypeInformation（fromSource/returns/MapStateDescriptor 显式注册）。 */
    public static <T extends Message> TypeInformation<T> typeInformation(Class<T> type) {
        return new ProtoTypeInformation<>(type);
    }

    private Parser<T> parser() {
        Parser<T> p = this.parser;
        if (p == null) {
            synchronized (this) {
                p = this.parser;
                if (p == null) {
                    try {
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
    public boolean isImmutableType() {
        return true;
    }

    @Override
    public TypeSerializer<T> duplicate() {
        return new ProtoTypeSerializer<>(type);
    }

    private T defaultInstance() {
        try {
            @SuppressWarnings("unchecked")
            T inst = (T) type.getMethod("getDefaultInstance").invoke(null);
            return inst;
        } catch (ReflectiveOperationException e) {
            throw new IllegalStateException("cannot obtain default instance for " + type.getName(), e);
        }
    }

    @Override
    public T createInstance() {
        return defaultInstance();
    }

    @Override
    public T copy(T from) {
        return from;
    }

    @Override
    public T copy(T from, T reuse) {
        return from;
    }

    @Override
    public int getLength() {
        return -1;
    }

    @Override
    public void serialize(T record, DataOutputView target) throws IOException {
        byte[] bytes = record.toByteArray();
        target.writeInt(bytes.length);
        target.write(bytes);
    }

    @Override
    public T deserialize(DataInputView source) throws IOException {
        int len = source.readInt();
        if (len < 0) {
            throw new IOException("negative protobuf message length: " + len);
        }
        byte[] bytes = new byte[len];
        source.readFully(bytes);
        try {
            return parser().parseFrom(bytes);
        } catch (IOException e) {
            throw new IOException("invalid protobuf " + type.getName(), e);
        }
    }

    @Override
    public T deserialize(T reuse, DataInputView source) throws IOException {
        return deserialize(source);
    }

    @Override
    public void copy(DataInputView source, DataOutputView target) throws IOException {
        int len = source.readInt();
        if (len < 0) {
            throw new IOException("negative protobuf message length: " + len);
        }
        target.writeInt(len);
        byte[] buf = new byte[Math.min(len, 8192)];
        int remaining = len;
        while (remaining > 0) {
            int chunk = Math.min(remaining, buf.length);
            source.readFully(buf, 0, chunk);
            target.write(buf, 0, chunk);
            remaining -= chunk;
        }
    }

    @Override
    public TypeSerializerSnapshot<T> snapshotConfiguration() {
        return new ProtoTypeSerializerSnapshot<>(type);
    }

    @Override
    public boolean equals(Object o) {
        if (this == o) {
            return true;
        }
        if (!(o instanceof ProtoTypeSerializer)) {
            return false;
        }
        ProtoTypeSerializer<?> that = (ProtoTypeSerializer<?>) o;
        return type.equals(that.type);
    }

    @Override
    public int hashCode() {
        return type.hashCode();
    }

    /** Checkpoint 序列化器兼容性快照：仅按 protobuf 消息类型判定兼容。 */
    public static final class ProtoTypeSerializerSnapshot<T extends Message>
            implements TypeSerializerSnapshot<T> {

        private static final int VERSION = 1;

        private Class<T> type;
        private String typeName;

        public ProtoTypeSerializerSnapshot() {
            // Flink 快照反序列化需要无参构造
        }

        public ProtoTypeSerializerSnapshot(Class<T> type) {
            this.type = type;
            this.typeName = type.getName();
        }

        @Override
        public int getCurrentVersion() {
            return VERSION;
        }

        @Override
        public void writeSnapshot(DataOutputView out) throws IOException {
            out.writeUTF(typeName != null ? typeName : type.getName());
        }

        @Override
        public void readSnapshot(int readVersion, DataInputView in, ClassLoader userCodeClassLoader)
                throws IOException {
            if (readVersion != VERSION) {
                throw new IOException("unsupported snapshot version: " + readVersion);
            }
            typeName = in.readUTF();
            try {
                @SuppressWarnings("unchecked")
                Class<T> clazz = (Class<T>) Class.forName(typeName, false, userCodeClassLoader);
                type = clazz;
            } catch (ClassNotFoundException e) {
                throw new IOException("cannot load protobuf message class: " + typeName, e);
            }
        }

        @Override
        public TypeSerializer<T> restoreSerializer() {
            return new ProtoTypeSerializer<>(type);
        }

        @Override
        public TypeSerializerSchemaCompatibility<T> resolveSchemaCompatibility(
                TypeSerializer<T> newSerializer) {
            if (newSerializer instanceof ProtoTypeSerializer
                    && ((ProtoTypeSerializer<?>) newSerializer).type.equals(type)) {
                return TypeSerializerSchemaCompatibility.compatibleAsIs();
            }
            return TypeSerializerSchemaCompatibility.incompatible();
        }

        @Override
        public boolean equals(Object o) {
            if (this == o) {
                return true;
            }
            if (!(o instanceof ProtoTypeSerializerSnapshot)) {
                return false;
            }
            ProtoTypeSerializerSnapshot<?> that = (ProtoTypeSerializerSnapshot<?>) o;
            return Objects.equals(typeName, that.typeName) && Objects.equals(type, that.type);
        }

        @Override
        public int hashCode() {
            return Objects.hash(typeName, type);
        }
    }

    /** 自定义 TypeInformation：确保 TypeExtractor/状态描述符落地到 ProtoTypeSerializer。 */
    public static final class ProtoTypeInformation<T extends Message> extends TypeInformation<T> {

        private static final long serialVersionUID = 1L;

        private final Class<T> type;

        public ProtoTypeInformation(Class<T> type) {
            this.type = Objects.requireNonNull(type, "type");
        }

        @Override
        public boolean isBasicType() {
            return false;
        }

        @Override
        public boolean isTupleType() {
            return false;
        }

        @Override
        public int getArity() {
            return 1;
        }

        @Override
        public int getTotalFields() {
            return 1;
        }

        @Override
        public Class<T> getTypeClass() {
            return type;
        }

        @Override
        public boolean isKeyType() {
            return false;
        }

        @Override
        @SuppressWarnings("deprecation")
        public TypeSerializer<T> createSerializer(ExecutionConfig config) {
            return new ProtoTypeSerializer<>(type);
        }

        @Override
        public TypeSerializer<T> createSerializer(SerializerConfig config) {
            return new ProtoTypeSerializer<>(type);
        }

        @Override
        public String toString() {
            return "ProtoTypeInformation<" + type.getName() + ">";
        }

        @Override
        public boolean equals(Object o) {
            if (this == o) {
                return true;
            }
            if (!(o instanceof ProtoTypeInformation)) {
                return false;
            }
            ProtoTypeInformation<?> that = (ProtoTypeInformation<?>) o;
            return type.equals(that.type);
        }

        @Override
        public int hashCode() {
            return type.hashCode();
        }

        @Override
        public boolean canEqual(Object o) {
            return o instanceof ProtoTypeInformation;
        }
    }
}
