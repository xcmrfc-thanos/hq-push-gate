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
import org.apache.flink.api.common.functions.OpenContext;
import org.apache.flink.api.common.functions.RuntimeContext;
import org.apache.flink.api.common.state.MapState;
import org.apache.flink.api.common.state.MapStateDescriptor;
import org.apache.flink.api.common.typeinfo.TypeInformation;
import org.apache.flink.metrics.Counter;
import org.apache.flink.metrics.Gauge;
import org.apache.flink.metrics.MetricGroup;
import org.apache.flink.metrics.groups.OperatorMetricGroup;
import org.apache.flink.streaming.api.TimerService;
import org.apache.flink.streaming.api.functions.co.KeyedCoProcessFunction;
import org.apache.flink.streaming.api.datastream.DataStream;
import org.apache.flink.streaming.api.environment.StreamExecutionEnvironment;
import org.apache.flink.streaming.api.functions.source.legacy.SourceFunction;
import org.apache.flink.util.Collector;
import org.junit.jupiter.api.Test;

import java.lang.reflect.Field;
import java.lang.reflect.Proxy;
import java.time.Duration;
import java.time.ZoneId;
import java.time.ZonedDateTime;
import java.util.ArrayList;
import java.util.Iterator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;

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

    @Test
    void pulseBothDirectionDownUsesPlungeTitle() throws Exception {
        String cond = "{\"threshold\":2,\"direction\":\"both\",\"window_sec\":30}";
        List<AlertEvent> out = run(
                List.of(rule("r-both-down", 1, "UPSERT", RuleType.PCT_CHANGE, cond, 0)),
                List.of(
                        tick(T0, 10.0, 10.0),
                        tick(T0 + 31_000L, 9.7, 10.0)));
        assertEquals(1, out.size());
        assertTrue(out.get(0).getTitle().contains("快速跳水"),
                "both 方向下跌必须输出 快速跳水，实际=" + out.get(0).getTitle());
        assertFalse(out.get(0).getTitle().contains("快速拉升"));
    }

    @Test
    void pulseOvernightGapResetsBaselineNoFalseSpike() throws Exception {
        String cond = "{\"threshold\":2,\"direction\":\"both\",\"window_sec\":60}";
        // 第二笔相隔 24h（隔夜），虽涨 5% 但属于跨交易日，必须重置基准不误报 60s 拉升
        List<AlertEvent> out = run(
                List.of(rule("r-overnight", 1, "UPSERT", RuleType.PCT_CHANGE, cond, 0)),
                List.of(
                        tick(T0, 10.0, 10.0),
                        tick(T0 + 24 * 3600_000L, 10.5, 10.0)));
        assertTrue(out.isEmpty(), "跨午休/隔夜窗口必须重置基准，不得误报脉冲");
    }

    @Test
    void pulseZeroRefPriceNeverProducesNan() throws Exception {
        String cond = "{\"threshold\":2,\"direction\":\"both\",\"window_sec\":30}";
        // 首笔 last=0 作为基准无法计算涨跌幅，重置后第二笔仍按新基准处理
        List<AlertEvent> out = run(
                List.of(rule("r-zero-ref", 1, "UPSERT", RuleType.PCT_CHANGE, cond, 0)),
                List.of(
                        tick(T0, 0.0, 10.0),
                        tick(T0 + 31_000L, 10.2, 10.0)));
        assertTrue(out.stream().noneMatch(e -> e.getDetailJson().contains("NaN")
                || e.getDetailJson().contains("Infinity")),
                "refP<=0 时禁止输出 NaN/Infinity");
    }

    /** 内存 MapState，用于直接驱动 KeyedCoProcessFunction 的 onTimer 清理断言。 */
    private static final class InMemoryMapState implements MapState<Object, Object> {
        private final Map<Object, Object> map = new LinkedHashMap<>();

        @Override
        public Object get(Object key) {
            return map.get(key);
        }

        @Override
        public void put(Object key, Object value) {
            map.put(key, value);
        }

        @Override
        public void putAll(Map<Object, Object> entries) {
            map.putAll(entries);
        }

        @Override
        public void remove(Object key) {
            map.remove(key);
        }

        @Override
        public boolean contains(Object key) {
            return map.containsKey(key);
        }

        @Override
        public Iterable<Map.Entry<Object, Object>> entries() {
            return map.entrySet();
        }

        @Override
        public Iterable<Object> keys() {
            return map.keySet();
        }

        @Override
        public Iterable<Object> values() {
            return map.values();
        }

        @Override
        public Iterator<Map.Entry<Object, Object>> iterator() {
            return map.entrySet().iterator();
        }

        @Override
        public boolean isEmpty() {
            return map.isEmpty();
        }

        @Override
        public void clear() {
            map.clear();
        }
    }

    @Test
    void onTimerCleansExpiredRuleAndConditionCache() throws Exception {
        RuleMatchFunction fn = new RuleMatchFunction();
        Map<String, MapState<?, ?>> states = new ConcurrentHashMap<>();
        RuntimeContext runtimeContext = (RuntimeContext) Proxy.newProxyInstance(
                RuleMatchFunctionTest.class.getClassLoader(),
                new Class<?>[]{RuntimeContext.class},
                (proxy, method, args) -> {
                    if ("getMapState".equals(method.getName())) {
                        MapStateDescriptor<?, ?> desc = (MapStateDescriptor<?, ?>) args[0];
                        return states.computeIfAbsent(desc.getName(),
                                k -> new InMemoryMapState());
                    }
                    if ("toString".equals(method.getName())) {
                        return "fake-runtime-context";
                    }
                    if ("hashCode".equals(method.getName())) {
                        return System.identityHashCode(proxy);
                    }
                    if ("equals".equals(method.getName())) {
                        return proxy == args[0];
                    }
                    return null;
                });
        fn.setRuntimeContext(runtimeContext);
        fn.open(new OpenContext() {});

        AtomicLong registeredTimer = new AtomicLong(-1L);
        TimerService timerService = new TimerService() {
            @Override
            public long currentProcessingTime() {
                return 0;
            }

            @Override
            public long currentWatermark() {
                return T0;
            }

            @Override
            public void registerProcessingTimeTimer(long time) {
            }

            @Override
            public void registerEventTimeTimer(long time) {
                registeredTimer.set(time);
            }

            @Override
            public void deleteProcessingTimeTimer(long time) {
            }

            @Override
            public void deleteEventTimeTimer(long time) {
            }
        };
        KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent>.Context ctx = fn.new Context() {
            @Override
            public Long timestamp() {
                return T0;
            }

            @Override
            public TimerService timerService() {
                return timerService;
            }

            @Override
            public <X> void output(org.apache.flink.util.OutputTag<X> outputTag, X value) {
            }

            @Override
            public String getCurrentKey() {
                return "A_SHARE:600519";
            }
        };

        long expireAt = T0 + 5_000L;
        String cond = "{\"threshold\":10,\"expire_at\":" + expireAt + "}";
        List<AlertEvent> collected = new ArrayList<>();
        Collector<AlertEvent> collector = new Collector<>() {
            @Override
            public void collect(AlertEvent record) {
                collected.add(record);
            }

            @Override
            public void close() {
            }
        };
        fn.processElement2(rule("r-exp-clean", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0),
                ctx, collector);
        assertEquals(expireAt, registeredTimer.get(), "UPSERT 必须注册 expire_at 事件时间定时器");

        // 触发一次匹配，填充 conditionCache
        fn.processElement1(tick(T0, 11.0, 10.0), null, collector);
        assertEquals(1, collected.size());

        Field rulesField = RuleMatchFunction.class.getDeclaredField("rules");
        rulesField.setAccessible(true);
        MapState<?, ?> rulesState = (MapState<?, ?>) rulesField.get(fn);
        Field cacheField = RuleMatchFunction.class.getDeclaredField("conditionCache");
        cacheField.setAccessible(true);
        Map<?, ?> cache = (Map<?, ?>) cacheField.get(fn);
        assertFalse(rulesState.isEmpty());
        assertFalse(cache.isEmpty());

        fn.onTimer(expireAt, null, collector);

        assertTrue(rulesState.isEmpty(), "onTimer 必须清理过期规则");
        assertTrue(cache.isEmpty(), "onTimer 必须清理 conditionCache");
        Field deletedField = RuleMatchFunction.class.getDeclaredField("deletedVer");
        deletedField.setAccessible(true);
        @SuppressWarnings("unchecked")
        MapState<Object, Object> deletedState =
                (MapState<Object, Object>) deletedField.get(fn);
        assertTrue(deletedState.contains("r-exp-clean"), "过期清理后应写入删除版本墓碑");

        // 过期清理后的规则不再触发
        fn.processElement1(tick(expireAt + 1_000L, 12.0, 10.0), null, collector);
        assertEquals(1, collected.size());
    }

    /** 简单计数 Counter，用于断言算子指标。 */
    private static final class SimpleCounter implements Counter {
        private final AtomicLong count = new AtomicLong();

        @Override public void inc() { count.incrementAndGet(); }
        @Override public void inc(long n) { count.addAndGet(n); }
        @Override public void dec() { count.decrementAndGet(); }
        @Override public void dec(long n) { count.addAndGet(-n); }
        @Override public long getCount() { return count.get(); }
    }

    @Test
    @SuppressWarnings("unchecked")
    void registersPrometheusGaugeAndCounters() throws Exception {
        RuleMatchFunction fn = new RuleMatchFunction();
        Map<String, MapState<?, ?>> states = new ConcurrentHashMap<>();
        Map<String, Counter> counters = new ConcurrentHashMap<>();
        Map<String, Gauge<?>> gauges = new ConcurrentHashMap<>();
        MetricGroup metricGroup = (MetricGroup) Proxy.newProxyInstance(
                RuleMatchFunctionTest.class.getClassLoader(),
                new Class<?>[]{OperatorMetricGroup.class},
                (proxy, method, args) -> {
                    switch (method.getName()) {
                        case "counter":
                            if (args.length == 1) {
                                return counters.computeIfAbsent((String) args[0],
                                        k -> new SimpleCounter());
                            }
                            return args[1];
                        case "gauge":
                            gauges.put((String) args[0], (Gauge<?>) args[1]);
                            return args[1];
                        case "toString":
                            return "fake-metric-group";
                        case "hashCode":
                            return System.identityHashCode(proxy);
                        case "equals":
                            return proxy == args[0];
                        default:
                            return null;
                    }
                });
        RuntimeContext runtimeContext = (RuntimeContext) Proxy.newProxyInstance(
                RuleMatchFunctionTest.class.getClassLoader(),
                new Class<?>[]{RuntimeContext.class},
                (proxy, method, args) -> {
                    if ("getMapState".equals(method.getName())) {
                        MapStateDescriptor<?, ?> desc = (MapStateDescriptor<?, ?>) args[0];
                        return states.computeIfAbsent(desc.getName(),
                                k -> new InMemoryMapState());
                    }
                    if ("getMetricGroup".equals(method.getName())) {
                        return metricGroup;
                    }
                    if ("toString".equals(method.getName())) {
                        return "fake-runtime-context-metrics";
                    }
                    if ("hashCode".equals(method.getName())) {
                        return System.identityHashCode(proxy);
                    }
                    if ("equals".equals(method.getName())) {
                        return proxy == args[0];
                    }
                    return null;
                });
        fn.setRuntimeContext(runtimeContext);
        fn.open(new OpenContext() {});

        Gauge<Integer> activeGauge = (Gauge<Integer>) gauges.get("ruleActiveRules");
        Counter hitCounter = counters.get("ruleHitTotal");
        Counter expiredCounter = counters.get("ruleExpiredCleanupTotal");
        assertNotNull(activeGauge, "必须注册活跃规则数 Gauge");
        assertNotNull(hitCounter, "必须注册命中总数 Counter");
        assertNotNull(expiredCounter, "必须注册过期清理总数 Counter");
        assertEquals(0, activeGauge.getValue());

        AtomicLong registeredTimer = new AtomicLong(-1L);
        TimerService timerService = new TimerService() {
            @Override public long currentProcessingTime() { return 0; }
            @Override public long currentWatermark() { return T0; }
            @Override public void registerProcessingTimeTimer(long time) { }
            @Override public void registerEventTimeTimer(long time) { registeredTimer.set(time); }
            @Override public void deleteProcessingTimeTimer(long time) { }
            @Override public void deleteEventTimeTimer(long time) { }
        };
        KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent>.Context ctx = fn.new Context() {
            @Override public Long timestamp() { return T0; }
            @Override public TimerService timerService() { return timerService; }
            @Override public <X> void output(org.apache.flink.util.OutputTag<X> outputTag, X value) { }
            @Override public String getCurrentKey() { return "A_SHARE:600519"; }
        };
        List<AlertEvent> collected = new ArrayList<>();
        Collector<AlertEvent> collector = new Collector<>() {
            @Override public void collect(AlertEvent record) { collected.add(record); }
            @Override public void close() { }
        };

        long expireAt = T0 + 5_000L;
        String cond = "{\"threshold\":10,\"expire_at\":" + expireAt + "}";
        fn.processElement2(rule("r-m1", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0),
                ctx, collector);
        assertEquals(1, activeGauge.getValue());
        // 同规则版本更新不重复计数活跃规则
        fn.processElement2(rule("r-m1", 2, "UPSERT", RuleType.PRICE_ABOVE, cond, 0),
                ctx, collector);
        assertEquals(1, activeGauge.getValue());
        fn.processElement2(rule("r-m2", 1, "UPSERT", RuleType.PRICE_ABOVE,
                "{\"threshold\":10}", 0), ctx, collector);
        assertEquals(2, activeGauge.getValue());

        // 两规则同时命中：命中 Counter +2
        fn.processElement1(tick(T0, 11.0, 10.0), null, collector);
        assertEquals(2, collected.size());
        assertEquals(2, hitCounter.getCount());

        // 删除规则：活跃数回落
        fn.processElement2(rule("r-m2", 2, "DELETE", RuleType.PRICE_ABOVE,
                "{\"threshold\":10}", 0), ctx, collector);
        assertEquals(1, activeGauge.getValue());

        // 过期清理：活跃数归零，过期清理 Counter +1
        fn.onTimer(expireAt, null, collector);
        assertEquals(0, activeGauge.getValue());
        assertEquals(1, expiredCounter.getCount());
    }
}
