package com.hqpush.flink.job;

import com.hqpush.contract.hqv1.Kline;
import com.hqpush.contract.hqv1.Tick;
import com.hqpush.flink.function.KlineWindowFunction;
import com.hqpush.flink.serde.ProtoDeserializer;
import com.hqpush.flink.serde.ProtoKafkaRecordSerializer;
import com.hqpush.flink.serde.ProtoTypeSerializer;
import org.apache.flink.api.common.eventtime.WatermarkStrategy;
import org.apache.flink.api.common.typeinfo.TypeInformation;
import org.apache.flink.configuration.ExternalizedCheckpointRetention;
import org.apache.flink.connector.base.DeliveryGuarantee;
import org.apache.flink.connector.kafka.sink.KafkaSink;
import org.apache.flink.connector.kafka.source.KafkaSource;
import org.apache.flink.connector.kafka.source.enumerator.initializer.OffsetsInitializer;
import org.apache.flink.streaming.api.datastream.DataStream;
import org.apache.flink.streaming.api.datastream.SingleOutputStreamOperator;
import org.apache.flink.streaming.api.environment.CheckpointConfig;
import org.apache.flink.streaming.api.environment.StreamExecutionEnvironment;
import org.apache.kafka.clients.consumer.OffsetResetStrategy;

import java.time.Duration;

/**
 * 1m K 线聚合 Flink 2.3.1 作业：{@code tick_raw} -> 1m 事件时间 OHLCV -> {@code snapshot_kline}
 * （消息契约参见 {@code docs/architecture/03-data-and-contracts.md}）。
 *
 * <p>所有源、水位线、窗口与汇算子均显式声明稳定 {@code uid}，支持 Savepoint 演进恢复。</p>
 */
public class KlineJob {

    public static void main(String[] args) throws Exception {
        String bootstrap = env("KAFKA_BROKERS", "kafka:9092");

        final StreamExecutionEnvironment env = StreamExecutionEnvironment.getExecutionEnvironment();
        env.enableCheckpointing(60_000);
        CheckpointConfig cpConfig = env.getCheckpointConfig();
        cpConfig.setCheckpointTimeout(120_000);
        cpConfig.setMinPauseBetweenCheckpoints(15_000);
        cpConfig.setTolerableCheckpointFailureNumber(3);
        cpConfig.setExternalizedCheckpointRetention(
                ExternalizedCheckpointRetention.RETAIN_ON_CANCELLATION);
        env.getConfig().setAutoWatermarkInterval(1000);

        TypeInformation<Tick> tickType = ProtoTypeSerializer.typeInformation(Tick.class);

        KafkaSource<Tick> tickSource = KafkaSource.<Tick>builder()
                .setBootstrapServers(bootstrap)
                .setTopics("tick_raw")
                .setGroupId("flink-kline")
                .setStartingOffsets(OffsetsInitializer.committedOffsets(OffsetResetStrategy.LATEST))
                .setDeserializer(new ProtoDeserializer<>(Tick.class))
                .build();

        DataStream<Tick> ticks = env.fromSource(
                        tickSource, WatermarkStrategy.noWatermarks(), "tick_raw", tickType)
                .uid("kline-tick-raw-source")
                .assignTimestampsAndWatermarks(
                        WatermarkStrategy.<Tick>forBoundedOutOfOrderness(Duration.ofSeconds(5))
                                .withIdleness(Duration.ofSeconds(10))
                                .withTimestampAssigner((t, ts) -> t.getTimestampMs()))
                .uid("kline-tick-raw-watermarks")
                .name("tick_raw-watermarks");

        DataStream<Kline> klines = buildKlines(ticks, true);

        KafkaSink<Kline> klineSink = KafkaSink.<Kline>builder()
                .setBootstrapServers(bootstrap)
                .setRecordSerializer(new ProtoKafkaRecordSerializer<>(
                        "snapshot_kline", k -> k.getMarket() + ":" + k.getSymbol()))
                .setDeliveryGuarantee(DeliveryGuarantee.AT_LEAST_ONCE)
                .build();

        klines.sinkTo(klineSink)
                .uid("snapshot-kline-sink")
                .name("snapshot_kline-sink");
        env.execute("kline-job");
    }

    /**
     * 1m K 线聚合段（Kafka 拓扑与本地 MiniCluster 测试共用；默认开启冷启动首笔基线）。
     */
    public static SingleOutputStreamOperator<Kline> buildKlines(DataStream<Tick> ticks) {
        return buildKlines(ticks, true);
    }

    /**
     * 按 {@code market:symbol} 分组构建 1m 事件时间 OHLCV 聚合段。
     *
     * @param ticks               已分配事件时间与水位线的行情 Tick 流
     * @param baselineOnFirstTick 冷启动首笔是否作为累计量基线（true 时首笔增量为 0）
     */
    public static SingleOutputStreamOperator<Kline> buildKlines(
            DataStream<Tick> ticks, boolean baselineOnFirstTick) {
        TypeInformation<Kline> klineType = ProtoTypeSerializer.typeInformation(Kline.class);
        return ticks
                .keyBy(t -> t.getMarket() + ":" + t.getSymbol())
                .process(new KlineWindowFunction(baselineOnFirstTick))
                .returns(klineType)
                .uid("kline-1m-window")
                .name("kline-1m");
    }

    private static String env(String key, String def) {
        String v = System.getenv(key);
        return v == null || v.isBlank() ? def : v;
    }
}
