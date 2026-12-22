package com.hqpush.flink.job;

import com.hqpush.contract.hqv1.Kline;
import com.hqpush.contract.hqv1.Tick;
import com.hqpush.flink.function.KlineAggregate;
import com.hqpush.flink.function.KlineWindowFunction;
import com.hqpush.flink.serde.ProtoDeserializer;
import com.hqpush.flink.serde.ProtoKafkaRecordSerializer;
import com.hqpush.flink.serde.ProtoTypeSerializer;
import org.apache.flink.api.common.eventtime.WatermarkStrategy;
import org.apache.flink.api.common.typeinfo.TypeInformation;
import org.apache.flink.connector.base.DeliveryGuarantee;
import org.apache.flink.connector.kafka.sink.KafkaRecordSerializationSchema;
import org.apache.flink.connector.kafka.sink.KafkaSink;
import org.apache.flink.connector.kafka.source.KafkaSource;
import org.apache.flink.connector.kafka.source.enumerator.initializer.OffsetsInitializer;
import org.apache.flink.streaming.api.datastream.DataStream;
import org.apache.flink.configuration.ExternalizedCheckpointRetention;
import org.apache.flink.streaming.api.environment.CheckpointConfig;
import org.apache.flink.streaming.api.environment.StreamExecutionEnvironment;

import java.time.Duration;

/**
 * K线作业：tick_raw -> 1m 窗口 OHLCV -> snapshot_kline（docs/04 §1/§2 冻结契约）。
 * 消费侧：ingest-worker 归档 ClickHouse kline_local；quote-push（后续批次）写 kline:cur 与 WS 推送。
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
        env.getConfig().setAutoWatermarkInterval(1000); // 周期 watermark 发射（B21 修复：fromSource 策略未被应用，须流级挂载）

        TypeInformation<Tick> tickType = ProtoTypeSerializer.typeInformation(Tick.class);

        KafkaSource<Tick> tickSource = KafkaSource.<Tick>builder()
                .setBootstrapServers(bootstrap)
                .setTopics("tick_raw")
                .setGroupId("flink-kline")
                .setStartingOffsets(OffsetsInitializer.latest())
                .setDeserializer(new ProtoDeserializer<>(Tick.parser(), Tick.class))
                .build();

        DataStream<Kline> klines = buildKlines(
                env.fromSource(tickSource, WatermarkStrategy.noWatermarks(), "tick_raw", tickType)
                        // B21 修复：策略经 fromSource 传入不生效（watermark 恒 Long.MIN_VALUE，窗口不闭合）；
                        // 改为流级 assignTimestampsAndWatermarks 挂载 + withIdleness（并行度>分区数时空闲源 subtask 不阻塞 watermark）
                        .assignTimestampsAndWatermarks(
                                WatermarkStrategy.<Tick>forBoundedOutOfOrderness(Duration.ofSeconds(5))
                                        .withIdleness(Duration.ofSeconds(10))
                                        .withTimestampAssigner((t, ts) -> t.getTimestampMs())),
                true)
                .name("kline-1m");

        KafkaSink<Kline> klineSink = KafkaSink.<Kline>builder()
                .setBootstrapServers(bootstrap)
                .setRecordSerializer(new ProtoKafkaRecordSerializer<Kline>(
                        "snapshot_kline", k -> k.getMarket() + ":" + k.getSymbol()))
                .setDeliveryGuarantee(DeliveryGuarantee.AT_LEAST_ONCE)
                .build();

        klines.sinkTo(klineSink).name("snapshot_kline-sink");
        env.execute("kline-job");
    }

    /**
     * 1m K线聚合段（Kafka 拓扑与本地 MiniCluster 测试共用，docs/04 §1 Kline）：
     * 按 market:symbol 分组 → 1m 事件时间窗口 → OHLCV 聚合 → begin_ts=窗口起点。
     */
    public static org.apache.flink.streaming.api.datastream.SingleOutputStreamOperator<Kline> buildKlines(
            DataStream<Tick> ticks) {
        return buildKlines(ticks, false);
    }

    /**
     * @param baselineOnFirstTick 冷启动首笔是否作为累计量基线（true 时首笔增量为 0，生产开启）
     */
    public static org.apache.flink.streaming.api.datastream.SingleOutputStreamOperator<Kline> buildKlines(
            DataStream<Tick> ticks, boolean baselineOnFirstTick) {
        TypeInformation<Kline> klineType = ProtoTypeSerializer.typeInformation(Kline.class);
        return ticks
                .keyBy(t -> t.getMarket() + ":" + t.getSymbol())
                .process(new KlineWindowFunction(baselineOnFirstTick))
                .returns(klineType)
                .name("kline-1m");
    }

    private static String env(String key, String def) {
        String v = System.getenv(key);
        return v == null || v.isBlank() ? def : v;
    }
}
