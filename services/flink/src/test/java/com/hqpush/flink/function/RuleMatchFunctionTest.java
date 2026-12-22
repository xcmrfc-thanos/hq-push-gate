package com.hqpush.flink.function;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.contract.hqv1.AlertEvent;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.RuleMsg;
import com.hqpush.contract.hqv1.RuleType;
import com.hqpush.contract.hqv1.Tick;
import com.hqpush.flink.serde.ProtoTypeSerializer;
import org.apache.flink.api.common.eventtime.WatermarkStrategy;
import org.apache.flink.api.common.typeinfo.TypeInformation;
import org.apache.flink.streaming.api.datastream.DataStream;
import org.apache.flink.streaming.api.environment.StreamExecutionEnvironment;
import org.apache.flink.streaming.api.functions.source.legacy.SourceFunction;
import org.junit.jupiter.api.Test;

import java.time.Duration;
import java.time.ZoneId;
import java.time.ZonedDateTime;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * RuleMatchFunction KeyedCoProcessFunction 本地 MiniCluster 用例（W3-A1 6 项负例/边界）。
 * 使用 flink-clients 本地 executeAndCollect，不引入额外测试依赖。
 */
class RuleMatchFunctionTest {

    private static final ObjectMapper M = new ObjectMapper();
    /** 2026-12-15（周二）10:00 Asia/Shanghai，避开周末拒绝分支。 */
    private static final long T0 = ZonedDateTime.of(2026, 12, 15, 10, 0, 0, 0,
            ZoneId.of("Asia/Shanghai")).toInstant().toEpochMilli();

    private static RuleMsg rule(String id, long version, String op, RuleType type,
                                String condition, int cooldownSec) {
        return RuleMsg.newBuilder()
                .setRuleId(id)
                .setVersion(version)
                .setOp(op)
                .setMarket(Market.A_SHARE)
                .setSymbol("600519")
                .setType(type)
                .setCondition(condition)
                .setCooldownSec(cooldownSec)
                .build();
    }

    private static Tick tick(long ts, double last, double preClose) {
        return Tick.newBuilder()
                .setMarket(Market.A_SHARE)
                .setSymbol("600519")
                .setExchange("SSE")
                .setTimestampMs(ts)
                .setLastPrice(last)
                .setPreClose(preClose)
                .setVolume(1000)
                .setAmount(10000)
                .setTraceId("trace-rule-test")
                .build();
    }

    /**
     * 顺序可控的测试 source：规则流全量发出后放行 tick 流，避免跨输入通道竞态。
     * 状态放静态 registry，source 实例仅持 String id（避免 ClosureCleaner 反射 JDK 锁内部字段）。
     */
    private static final Map<String, SourceSpec<?>> SOURCE_SPECS = new ConcurrentHashMap<>();
    private static final AtomicInteger SOURCE_SEQ = new AtomicInteger();

    private static final class SourceSpec<T> {
        final List<T> items;
        final CountDownLatch signalDone;
        final CountDownLatch waitFor;
        final long delayMs;

        SourceSpec(List<T> items, CountDownLatch signalDone,
                   CountDownLatch waitFor, long delayMs) {
            this.items = items;
            this.signalDone = signalDone;
            this.waitFor = waitFor;
            this.delayMs = delayMs;
        }
    }

    private static final class ListSource<T> implements SourceFunction<T> {
        private final String id;
        private volatile boolean running = true;

        ListSource(String id) {
            this.id = id;
        }

        @Override
        @SuppressWarnings("unchecked")
        public void run(SourceContext<T> ctx) throws Exception {
            SourceSpec<T> spec = (SourceSpec<T>) SOURCE_SPECS.remove(id);
            try {
                if (spec.waitFor != null) {
                    spec.waitFor.await(10, TimeUnit.SECONDS);
                }
                if (spec.delayMs > 0) {
                    Thread.sleep(spec.delayMs);
                }
                for (T item : spec.items) {
                    if (!running) {
                        return;
                    }
                    synchronized (ctx.getCheckpointLock()) {
                        ctx.collect(item);
                    }
                }
            } finally {
                if (spec.signalDone != null) {
                    spec.signalDone.countDown();
                }
            }
        }

        @Override
        public void cancel() {
            running = false;
        }
    }

    private static <T> ListSource<T> newSource(
            List<T> items, CountDownLatch signalDone, CountDownLatch waitFor, long delayMs) {
        String id = "src-" + SOURCE_SEQ.incrementAndGet();
        SOURCE_SPECS.put(id, new SourceSpec<>(items, signalDone, waitFor, delayMs));
        return new ListSource<>(id);
    }

    private static List<AlertEvent> run(List<RuleMsg> rules, List<Tick> ticks) throws Exception {
        StreamExecutionEnvironment env = StreamExecutionEnvironment.getExecutionEnvironment();
        env.setParallelism(1);
        env.setBufferTimeout(0);

        TypeInformation<RuleMsg> ruleType = ProtoTypeSerializer.typeInformation(RuleMsg.class);
        TypeInformation<Tick> tickType = ProtoTypeSerializer.typeInformation(Tick.class);
        TypeInformation<AlertEvent> alertType = ProtoTypeSerializer.typeInformation(AlertEvent.class);

        CountDownLatch rulesReady = new CountDownLatch(1);
        DataStream<RuleMsg> ruleStream = env
                .addSource(newSource(rules, rulesReady, null, 0L))
                .returns(ruleType);
        DataStream<Tick> tickStream = env
                .addSource(newSource(ticks, null, rulesReady, 150L))
                .returns(tickType)
                .assignTimestampsAndWatermarks(
                        WatermarkStrategy.<Tick>forBoundedOutOfOrderness(Duration.ofMillis(1))
                                .withTimestampAssigner((t, ts) -> t.getTimestampMs()));

        DataStream<AlertEvent> alerts = tickStream
                .keyBy(t -> t.getMarket().name() + ":" + t.getSymbol())
                .connect(ruleStream.keyBy(r -> r.getMarket().name() + ":" + r.getSymbol()))
                .process(new RuleMatchFunction(), alertType);
        return alerts.executeAndCollect("rule-match-test", 100);
    }

    @Test
    void deletedRuleNotResurrectedByLateUpsert() throws Exception {
        String cond = "{\"threshold\":10}";
        List<AlertEvent> out = run(List.of(
                rule("r-del", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0),
                rule("r-del", 2, "DELETE", RuleType.PRICE_ABOVE, cond, 0),
                rule("r-del", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0)),
                List.of(tick(T0, 11.0, 10.0)));
        assertTrue(out.isEmpty(), "已删除规则不得被迟到 UPSERT v1 复活");
    }

    @Test
    void lateOldDeleteDoesNotRemoveNewerRule() throws Exception {
        String cond = "{\"threshold\":10}";
        List<AlertEvent> out = run(List.of(
                rule("r-ver", 2, "UPSERT", RuleType.PRICE_ABOVE, cond, 0),
                rule("r-ver", 1, "DELETE", RuleType.PRICE_ABOVE, cond, 0)),
                List.of(tick(T0, 11.0, 10.0)));
        assertEquals(1, out.size(), "旧版本 DELETE v1 不应删除 v2 规则");
    }

    @Test
    void pulseRuleRespectsCooldown() throws Exception {
        String cond = "{\"threshold\":2,\"direction\":\"up\",\"window_sec\":30}";
        long t1 = T0 + 31_000L;
        long t2 = t1 + 31_000L;
        List<AlertEvent> out = run(
                List.of(rule("r-pulse", 1, "UPSERT", RuleType.PCT_CHANGE, cond, 60)),
                List.of(
                        tick(T0, 10.0, 10.0),
                        tick(t1, 10.5, 10.0),
                        tick(t2, 11.1, 10.0)));
        assertEquals(1, out.size(), "window_sec 脉冲规则在冷却期内二次触发必须被拦截");
    }

    @Test
    void onceRuleTriggersOnlyOnce() throws Exception {
        String cond = "{\"threshold\":10,\"once\":true}";
        List<AlertEvent> out = run(
                List.of(rule("r-once", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0)),
                List.of(
                        tick(T0, 11.0, 10.0),
                        tick(T0 + 1_000L, 11.5, 10.0)));
        assertEquals(1, out.size(), "once=true 规则连续 2 笔命中 Tick 仅触发 1 次");
    }

    @Test
    void expiredRuleDoesNotTrigger() throws Exception {
        String cond = "{\"threshold\":10,\"expire_at\":" + (T0 - 1_000L) + "}";
        List<AlertEvent> out = run(
                List.of(rule("r-exp", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0)),
                List.of(tick(T0, 11.0, 10.0)));
        assertTrue(out.isEmpty(), "expire_at 已过期规则不得触发");
    }

    @Test
    void detailJsonContainsChangeRate() throws Exception {
        String cond = "{\"threshold\":10}";
        List<AlertEvent> out = run(
                List.of(rule("r-detail", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0)),
                List.of(tick(T0, 11.0, 10.0)));
        assertEquals(1, out.size());
        String detail = out.get(0).getDetailJson();
        JsonNode node = M.readTree(detail);
        assertNotNull(node);
        assertTrue(node.isObject(), "detailJson 必须是合法 JSON 对象");
        assertTrue(node.has("changeRate"), "detailJson 必须包含 changeRate 字段");
        assertTrue(Math.abs(node.path("changeRate").asDouble() - 10.0) < 1e-3,
                "changeRate 应为百分比浮点: " + detail);
        assertFalse(detail.contains("NaN"));
    }
}
