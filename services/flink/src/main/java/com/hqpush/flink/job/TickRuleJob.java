package com.hqpush.flink.job;

import com.hqpush.contract.hqv1.AlertEvent;
import com.hqpush.contract.hqv1.RuleMsg;
import com.hqpush.contract.hqv1.Tick;
import com.hqpush.flink.function.RuleMatchFunction;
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
import org.apache.flink.streaming.api.environment.CheckpointConfig;
import org.apache.flink.streaming.api.environment.StreamExecutionEnvironment;
import org.apache.kafka.clients.consumer.OffsetResetStrategy;

import java.time.Duration;

/**
 * 实时规则匹配 Flink 2.3.1 作业：ticks 与 rules 统一 {@code keyBy(market:symbol)} ->
 * {@link RuleMatchFunction} 本地状态匹配 -> {@code alert_event}
 * （消息契约与架构决策参见 {@code docs/architecture/03-data-and-contracts.md} 与
 * {@code docs/architecture/07-adr.md}）。
 *
 * <p>所有源、水位线、匹配与汇算子均显式声明稳定 {@code uid}，支持 Savepoint 演进恢复。</p>
 */
public class TickRuleJob {

    public static void main(String[] args) throws Exception {
        String bootstrap = env("KAFKA_BROKERS", "kafka:9092");
        String ruleGroup = env("RULE_BCAST_GROUP", "flink-rules-bcast");

        final StreamExecutionEnvironment env = StreamExecutionEnvironment.getExecutionEnvironment();
        env.enableCheckpointing(60_000);
        CheckpointConfig checkpointConfig = env.getCheckpointConfig();
        checkpointConfig.setCheckpointTimeout(120_000L);
        checkpointConfig.setMinPauseBetweenCheckpoints(15_000L);
        checkpointConfig.setTolerableCheckpointFailureNumber(3);
        checkpointConfig.setExternalizedCheckpointRetention(
                ExternalizedCheckpointRetention.RETAIN_ON_CANCELLATION);
        env.getConfig().setAutoWatermarkInterval(1000L);

        TypeInformation<Tick> tickType = ProtoTypeSerializer.typeInformation(Tick.class);
        TypeInformation<RuleMsg> ruleType = ProtoTypeSerializer.typeInformation(RuleMsg.class);
        TypeInformation<AlertEvent> alertType = ProtoTypeSerializer.typeInformation(AlertEvent.class);

        KafkaSource<Tick> tickSource = KafkaSource.<Tick>builder()
                .setBootstrapServers(bootstrap)
                .setTopics("tick_raw")
                .setGroupId("flink-rules")
                .setStartingOffsets(OffsetsInitializer.committedOffsets(OffsetResetStrategy.LATEST))
                .setDeserializer(new ProtoDeserializer<>(Tick.class))
                .build();

        KafkaSource<RuleMsg> ruleSource = KafkaSource.<RuleMsg>builder()
                .setBootstrapServers(bootstrap)
                .setTopics("rule_bcast")
                .setGroupId(ruleGroup)
                .setStartingOffsets(OffsetsInitializer.earliest())
                .setDeserializer(new ProtoDeserializer<>(RuleMsg.class))
                .build();

        DataStream<Tick> ticks = env.fromSource(
                        tickSource, WatermarkStrategy.noWatermarks(), "tick_raw", tickType)
                .uid("tick-raw-source")
                .assignTimestampsAndWatermarks(
                        WatermarkStrategy.<Tick>forBoundedOutOfOrderness(Duration.ofSeconds(5))
                                .withIdleness(Duration.ofSeconds(15))
                                .withTimestampAssigner((t, ts) -> t.getTimestampMs()))
                .uid("tick-raw-watermarks")
                .name("tick_raw-watermarks");

        // rules 流空闲时通过 withIdleness 释放双流算子 Watermark，确保 onTimer 过期清理正常推进
        DataStream<RuleMsg> rules = env.fromSource(
                        ruleSource,
                        WatermarkStrategy.<RuleMsg>noWatermarks().withIdleness(Duration.ofSeconds(10)),
                        "rule_bcast",
                        ruleType)
                .uid("rule-bcast-source");

        DataStream<AlertEvent> alerts = ticks
                .keyBy(t -> t.getMarket().name() + ":" + t.getSymbol())
                .connect(rules.keyBy(r -> r.getMarket().name() + ":" + r.getSymbol()))
                .process(new RuleMatchFunction(), alertType)
                .uid("rule-match-process")
                .name("rule-match");

        KafkaSink<AlertEvent> alertSink = KafkaSink.<AlertEvent>builder()
                .setBootstrapServers(bootstrap)
                .setRecordSerializer(new ProtoKafkaRecordSerializer<>(
                        "alert_event", e -> String.valueOf(e.getRuleId())))
                .setDeliveryGuarantee(DeliveryGuarantee.AT_LEAST_ONCE)
                .build();

        alerts.sinkTo(alertSink)
                .uid("alert-event-sink")
                .name("alert_event-sink");
        env.execute("tick-rule-job");
    }

    private static String env(String key, String def) {
        String v = System.getenv(key);
        return v == null || v.isBlank() ? def : v;
    }
}
