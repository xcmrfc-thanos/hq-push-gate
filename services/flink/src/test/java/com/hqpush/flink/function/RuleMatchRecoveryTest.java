package com.hqpush.flink.function;

import com.fasterxml.jackson.databind.JsonNode;
import com.hqpush.contract.hqv1.AlertEvent;
import com.hqpush.contract.hqv1.Kline;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.RuleMsg;
import com.hqpush.contract.hqv1.RuleType;
import com.hqpush.contract.hqv1.Tick;
import com.hqpush.flink.job.KlineJob;
import com.hqpush.flink.serde.ProtoTypeSerializer;
import org.apache.flink.api.common.eventtime.WatermarkStrategy;
import org.apache.flink.api.common.functions.*;
import org.apache.flink.api.common.state.*;
import org.apache.flink.api.connector.sink2.*;
import org.apache.flink.configuration.*;
import org.apache.flink.core.execution.*;
import org.apache.flink.metrics.MetricGroup;
import org.apache.flink.metrics.groups.OperatorMetricGroup;
import org.apache.flink.streaming.api.datastream.DataStream;
import org.apache.flink.streaming.api.environment.StreamExecutionEnvironment;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

import java.lang.reflect.Proxy;
import java.nio.file.Path;
import java.time.Duration;
import java.util.*;
import java.util.concurrent.*;
import java.util.concurrent.atomic.AtomicInteger;

import static com.hqpush.flink.function.FlinkRuleTestHarness.*;
import static org.junit.jupiter.api.Assertions.*;

/**
 * 本地 MiniCluster 确定性 Savepoint 快照与恢复集成测试（零状态丢失验证）。
 *
 * <p>覆盖 {@link RuleMatchFunction} 算子级 {@code CheckpointedFunction} 活跃规则 Gauge、
 * Keyed 规则集/{@code onceFired}/{@link SpikeSlidingWindow} 滑动窗状态，以及
 * {@link KlineWindowFunction} 跨 Savepoint 窗口/累计基线恢复与 30 天 {@link StateTtlConfig} 契约。</p>
 */
class RuleMatchRecoveryTest {

    private static final AtomicInteger OBSERVED_ACTIVE_RULES = new AtomicInteger(-1);
    private static final Map<String, CopyOnWriteArrayList<Object>> SINK_OUT = new ConcurrentHashMap<>();
    private static final Map<String, CountDownLatch> SINK_LATCH = new ConcurrentHashMap<>();

    @Test
    void miniClusterSavepointRecoversActiveGaugeRulesOnceAndSpikeWindow(@TempDir Path spDir) throws Exception {
        CountDownLatch phase1Ready = resetSink("rule-p1", 1);
        CompletableFuture<Void> rulesReady = new CompletableFuture<>();
        CompletableFuture<Void> holdOpen = new CompletableFuture<>();
        List<RuleMsg> rules = List.of(
                rule("r-price", 1, "UPSERT", RuleType.PRICE_ABOVE, "{\"threshold\":20}", 0),
                rule("r-spike", 1, "UPSERT", RuleType.PCT_CHANGE,
                        "{\"threshold\":2,\"direction\":\"up\",\"window_sec\":30}", 60),
                rule("r-once", 1, "UPSERT", RuleType.PRICE_BELOW, "{\"threshold\":9.9,\"once\":true}", 0));
        List<Tick> phase1Ticks = List.of(tick(BASE_TS, 10.0, 10.0), tick(BASE_TS + 20_000L, 9.8, 10.0));

        String savepointPath;
        JobClient job1 = startRuleJob(null, rules, phase1Ticks, rulesReady, holdOpen, "rule-p1");
        try {
            assertTrue(phase1Ready.await(20, TimeUnit.SECONDS), "Phase 1 barrier alert must fire before savepoint");
            savepointPath = job1.stopWithSavepoint(
                    false, spDir.toUri().toString(), SavepointFormatType.CANONICAL).get(30, TimeUnit.SECONDS);
            assertNotNull(savepointPath);
        } finally {
            holdOpen.complete(null);
        }

        // Phase 2：从 Savepoint 恢复，规则流为空，验证 Gauge、Keyed 规则、onceFired 与 SPIKE 滑动窗零丢失
        OBSERVED_ACTIVE_RULES.set(-1);
        resetSink("rule-p2", 0);
        List<Tick> phase2Ticks = List.of(
                tick(BASE_TS + 35_000L, 10.05, 10.0), // 相对恢复窗口内 t=20s(9.8) 涨幅 +2.55% -> 命中 r-spike
                tick(BASE_TS + 36_000L, 9.5, 10.0),   // r-once 已在 Phase 1 触发，恢复后不得重复触发
                tick(BASE_TS + 37_000L, 21.0, 10.0)); // 命中恢复的 r-price (>=20)
        startRuleJob(savepointPath, List.of(), phase2Ticks, null, null, "rule-p2")
                .getJobExecutionResult().get(30, TimeUnit.SECONDS);

        assertEquals(3, OBSERVED_ACTIVE_RULES.get(), "CheckpointedFunction 恢复后活跃规则 Gauge 必须为 3");
        List<AlertEvent> alerts = SINK_OUT.get("rule-p2").stream().map(AlertEvent.class::cast).toList();
        assertEquals(2, alerts.size(), "恢复后应仅命中 r-spike 与 r-price，r-once 不得重复触发");
        assertEquals("r-spike", alerts.get(0).getRuleId());
        JsonNode spikeDetail = MAPPER.readTree(alerts.get(0).getDetailJson());
        assertEquals(9.8, spikeDetail.path("ref").asDouble(), 1e-4);
        assertEquals(10.05, spikeDetail.path("last").asDouble(), 1e-4);
        assertEquals("r-price", alerts.get(1).getRuleId());
    }

    @Test
    void miniClusterSavepointRecoversKlineWindowAndEnforcesStateTtl(@TempDir Path spDir) throws Exception {
        assertKlineCumulativeDescriptorsEnable30DayTtl();
        long m0 = 1788505080000L, m1 = m0 + 60_000L;
        CountDownLatch m0Closed = resetSink("kline-p1", 1);
        CompletableFuture<Void> holdOpen = new CompletableFuture<>();
        List<Tick> phase1Ticks = List.of(
                klineTick(m0 + 10_000L, 10.0, 100, 1_000),
                klineTick(m0 + 40_000L, 11.0, 150, 1_500),
                klineTick(m1 + 10_000L, 12.0, 200, 2_000)); // watermark 推过 m0 闭窗，m1 保持在途

        String savepointPath;
        JobClient job1 = startKlineJob(null, phase1Ticks, holdOpen, "kline-p1");
        try {
            assertTrue(m0Closed.await(20, TimeUnit.SECONDS), "minute0 K 线闭窗后才触发 Savepoint");
            savepointPath = job1.stopWithSavepoint(
                    false, spDir.toUri().toString(), SavepointFormatType.CANONICAL).get(30, TimeUnit.SECONDS);
        } finally {
            holdOpen.complete(null);
        }
        assertEquals(50.0, ((Kline) SINK_OUT.get("kline-p1").get(0)).getVolume(), 1e-6);

        // Phase 2：从 Savepoint 恢复，续写 m1 尾笔并闭窗，验证在途窗口 + TTL 累计基线均零丢失
        resetSink("kline-p2", 0);
        startKlineJob(savepointPath, List.of(klineTick(m1 + 45_000L, 12.5, 240, 2_400)), null, "kline-p2")
                .getJobExecutionResult().get(30, TimeUnit.SECONDS);

        List<Kline> p2Bars = SINK_OUT.get("kline-p2").stream().map(Kline.class::cast)
                .sorted(Comparator.comparingLong(Kline::getBeginTsMs)).toList();
        assertEquals(1, p2Bars.size());
        assertEquals(m1, p2Bars.get(0).getBeginTsMs());
        assertEquals(12.0, p2Bars.get(0).getOpen(), 1e-6, "恢复后必须保留 Savepoint 前的 minute1 开盘价");
        assertEquals(12.5, p2Bars.get(0).getClose(), 1e-6);
        assertEquals(90.0, p2Bars.get(0).getVolume(), 1e-6, "恢复后 minute1 成交量必须按恢复基线 150 计算 240-150=90");
    }

    private static void assertKlineCumulativeDescriptorsEnable30DayTtl() {
        assertTrue(org.apache.flink.api.common.typeinfo.TypeInformation.of(KlineWindowFunction.KlineBaselineState.class)
                        instanceof org.apache.flink.api.java.typeutils.PojoTypeInfo,
                "KlineBaselineState 必须走 Flink PojoSerializer 零 Kryo 回退");
        Map<String, ValueStateDescriptor<?>> captured = new ConcurrentHashMap<>();
        KlineWindowFunction fn = new KlineWindowFunction(true);
        ClassLoader cl = RuleMatchRecoveryTest.class.getClassLoader();
        MetricGroup mg = (MetricGroup) Proxy.newProxyInstance(cl, new Class<?>[]{OperatorMetricGroup.class},
                (p, m, a) -> "counter".equals(m.getName()) ? new FlinkRuleTestHarness.SimpleCounter() : null);
        RuntimeContext rc = (RuntimeContext) Proxy.newProxyInstance(cl, new Class<?>[]{RuntimeContext.class},
                (p, m, a) -> "getState".equals(m.getName())
                        ? record(captured, (ValueStateDescriptor<?>) a[0])
                        : "getMetricGroup".equals(m.getName()) ? mg : null);
        fn.setRuntimeContext(rc);
        fn.open(new OpenContext() {});
        assertEquals(1, captured.size(), "累计基线必须合并为单个 ValueState");
        ValueStateDescriptor<?> desc = captured.get(KlineWindowFunction.BASELINE_STATE_NAME);
        assertNotNull(desc, "must register kline-baseline ValueState");
        StateTtlConfig ttl = assertDoesNotThrow(desc::getTtlConfig);
        assertTrue(ttl.isEnabled(), "kline-baseline must enable StateTTL");
        assertEquals(Duration.ofDays(30), ttl.getTimeToLive());
        assertEquals(StateTtlConfig.UpdateType.OnCreateAndWrite, ttl.getUpdateType());
        assertEquals(StateTtlConfig.StateVisibility.NeverReturnExpired, ttl.getStateVisibility());
    }

    private static Object record(Map<String, ValueStateDescriptor<?>> map, ValueStateDescriptor<?> desc) {
        map.put(desc.getName(), desc);
        return null;
    }

    private static CountDownLatch resetSink(String key, int expected) {
        SINK_OUT.put(key, new CopyOnWriteArrayList<>());
        if (expected <= 0) {
            SINK_LATCH.remove(key);
            return null;
        }
        CountDownLatch latch = new CountDownLatch(expected);
        SINK_LATCH.put(key, latch);
        return latch;
    }

    private static JobClient startRuleJob(String savepointPath, List<RuleMsg> rules, List<Tick> ticks,
                                          CompletableFuture<Void> rulesReady, CompletableFuture<Void> holdOpen,
                                          String sinkKey) throws Exception {
        StreamExecutionEnvironment env = localEnv(savepointPath);
        DataStream<RuleMsg> ruleStream = env.fromSource(
                        OrderedTestSource.holdUntil(rules, rulesReady, null, 120L, holdOpen),
                        WatermarkStrategy.<RuleMsg>noWatermarks().withIdleness(Duration.ofMillis(50)),
                        "recovery-rules", ProtoTypeSerializer.typeInformation(RuleMsg.class)).uid("rule-bcast-source");
        DataStream<Tick> tickStream = env.fromSource(
                        OrderedTestSource.holdUntil(ticks, null, rulesReady, 0L, holdOpen),
                        WatermarkStrategy.noWatermarks(),
                        "recovery-ticks", ProtoTypeSerializer.typeInformation(Tick.class)).uid("tick-raw-source")
                .assignTimestampsAndWatermarks(WatermarkStrategy.<Tick>forBoundedOutOfOrderness(Duration.ofMillis(1))
                        .withTimestampAssigner((t, ts) -> t.getTimestampMs())).uid("tick-raw-watermarks");
        tickStream.keyBy(t -> t.getMarket().name() + ":" + t.getSymbol())
                .connect(ruleStream.keyBy(r -> r.getMarket().name() + ":" + r.getSymbol()))
                .process(new ObservableRuleMatchFunction(), ProtoTypeSerializer.typeInformation(AlertEvent.class))
                .uid("rule-match-process").sinkTo(new CollectingSink<>(sinkKey)).uid("alert-event-sink");
        return env.executeAsync("rule-recovery-" + sinkKey);
    }

    private static JobClient startKlineJob(String savepointPath, List<Tick> ticks,
                                           CompletableFuture<Void> holdOpen, String sinkKey) throws Exception {
        StreamExecutionEnvironment env = localEnv(savepointPath);
        DataStream<Tick> tickStream = env.fromSource(
                        OrderedTestSource.holdUntil(ticks, null, null, 0L, holdOpen),
                        WatermarkStrategy.noWatermarks(),
                        "kline-ticks", ProtoTypeSerializer.typeInformation(Tick.class)).uid("kline-tick-raw-source")
                .assignTimestampsAndWatermarks(WatermarkStrategy.<Tick>forMonotonousTimestamps()
                        .withTimestampAssigner((t, ts) -> t.getTimestampMs())).uid("kline-tick-raw-watermarks");
        KlineJob.buildKlines(tickStream, true).sinkTo(new CollectingSink<>(sinkKey)).uid("snapshot-kline-sink");
        return env.executeAsync("kline-recovery-" + sinkKey);
    }

    private static StreamExecutionEnvironment localEnv(String savepointPath) {
        Configuration cfg = new Configuration();
        cfg.set(CheckpointingOptions.ENABLE_CHECKPOINTS_AFTER_TASKS_FINISH, true);
        if (savepointPath != null) { cfg.set(StateRecoveryOptions.SAVEPOINT_PATH, savepointPath); }
        StreamExecutionEnvironment env = StreamExecutionEnvironment.createLocalEnvironment(1, cfg);
        env.setBufferTimeout(0);
        return env;
    }

    private static Tick klineTick(long tsMs, double price, double vol, double amt) {
        return Tick.newBuilder().setMarket(Market.A_SHARE).setSymbol("600519").setExchange("SSE")
                .setTimestampMs(tsMs).setLastPrice(price).setVolume(vol).setAmount(amt).build();
    }

    private static final class ObservableRuleMatchFunction extends RuleMatchFunction {
        private static final long serialVersionUID = 1L;
        @Override public void open(OpenContext openContext) {
            super.open(openContext);
            OBSERVED_ACTIVE_RULES.set(activeRuleCount());
        }
    }

    private static final class CollectingSink<T> implements Sink<T> {
        private static final long serialVersionUID = 1L;
        private final String key;
        CollectingSink(String key) { this.key = key; }

        @Override
        public SinkWriter<T> createWriter(WriterInitContext context) {
            return new SinkWriter<>() {
                @Override public void write(T element, Context ctx) {
                    SINK_OUT.computeIfAbsent(key, k -> new CopyOnWriteArrayList<>()).add(element);
                    CountDownLatch latch = SINK_LATCH.get(key);
                    if (latch != null) { latch.countDown(); }
                }
                @Override public void flush(boolean endOfInput) {}
                @Override public void close() {}
            };
        }
    }
}
