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
 * U0 规则作业主入口（W3-A1）：ticks/rules 统一 keyBy(market:symbol) -> KeyedCoProcess 状态匹配。
 * Topic 与消息契约为冻结项（docs/04 §2）；Kafka 连接器版本与 Flink 1.20 兼容矩阵见 docs/09 §7.1。
 */
public class TickRuleJob {

    public static void main(String[] args) throws Exception {
        String bootstrap = env("KAFKA_BROKERS", "kafka:9092");
        // 消费组可覆盖：rule_bcast 用 earliest 重放建规则状态（重启丢状态，docs/10 §11.8）；
        // 无 savepoint 的本地/联调场景换新组名即强制全量重放规则。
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

        // tick_raw：组消费，事件时间语义在流级挂载（fromSource 传 noWatermarks，遵守 B21 修复口径）
        KafkaSource<Tick> tickSource = KafkaSource.<Tick>builder()
                .setBootstrapServers(bootstrap)
                .setTopics("tick_raw")
                .setGroupId("flink-rules")
                .setStartingOffsets(OffsetsInitializer.latest())
                .setDeserializer(new ProtoDeserializer<>(Tick.parser(), Tick.class))
                .build();

        // rule_bcast：从最早开始保证规则状态可重建（keyBy(market:symbol) 进入各 Key 状态）
        KafkaSource<RuleMsg> ruleSource = KafkaSource.<RuleMsg>builder()
                .setBootstrapServers(bootstrap)
                .setTopics("rule_bcast")
                .setGroupId(ruleGroup)
                .setStartingOffsets(OffsetsInitializer.earliest())
                .setDeserializer(new ProtoDeserializer<>(RuleMsg.parser(), RuleMsg.class))
                .build();

        DataStream<Tick> ticks = env.fromSource(tickSource,
                        WatermarkStrategy.noWatermarks(), "tick_raw", tickType)
                .assignTimestampsAndWatermarks(
                        WatermarkStrategy.<Tick>forBoundedOutOfOrderness(Duration.ofSeconds(5))
                                .withIdleness(Duration.ofSeconds(15))
                                .withTimestampAssigner((t, ts) -> t.getTimestampMs()));

        // rules 流不产生事件时间，但必须与 ticks 双流对齐：withIdleness 让空闲规则输入不阻塞
        // 双流算子的 Watermark 推进，否则 onTimer 过期清理/conditionCache 回收永不触发。
        DataStream<RuleMsg> rules = env.fromSource(ruleSource,
                WatermarkStrategy.<RuleMsg>noWatermarks().withIdleness(Duration.ofSeconds(10)),
                "rule_bcast", ruleType);

        DataStream<AlertEvent> alerts = ticks
                .keyBy(t -> t.getMarket().name() + ":" + t.getSymbol())
                .connect(rules.keyBy(r -> r.getMarket().name() + ":" + r.getSymbol()))
                .process(new RuleMatchFunction(), alertType)
                .name("rule-match");

        KafkaSink<AlertEvent> alertSink = KafkaSink.<AlertEvent>builder()
                .setBootstrapServers(bootstrap)
                .setRecordSerializer(new ProtoKafkaRecordSerializer<AlertEvent>(
                        "alert_event", e -> String.valueOf(e.getRuleId())))
                .setDeliveryGuarantee(DeliveryGuarantee.AT_LEAST_ONCE)
                .build();

        alerts.sinkTo(alertSink).name("alert_event-sink");
        env.execute("tick-rule-job");
    }

    private static String env(String key, String def) {
        String v = System.getenv(key);
        return v == null || v.isBlank() ? def : v;
    }
}
