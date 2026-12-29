package com.hqpush.flink.function;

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
import org.apache.flink.api.common.state.ListState;
import org.apache.flink.api.common.state.ListStateDescriptor;
import org.apache.flink.api.common.state.MapState;
import org.apache.flink.api.common.state.MapStateDescriptor;
import org.apache.flink.api.common.state.OperatorStateStore;
import org.apache.flink.api.common.state.ValueState;
import org.apache.flink.api.common.state.ValueStateDescriptor;
import org.apache.flink.api.common.typeinfo.TypeInformation;
import org.apache.flink.metrics.Counter;
import org.apache.flink.metrics.Gauge;
import org.apache.flink.metrics.MetricGroup;
import org.apache.flink.metrics.groups.OperatorMetricGroup;
import org.apache.flink.runtime.state.FunctionInitializationContext;
import org.apache.flink.runtime.state.FunctionSnapshotContext;
import org.apache.flink.streaming.api.TimerService;
import org.apache.flink.streaming.api.datastream.DataStream;
import org.apache.flink.streaming.api.environment.StreamExecutionEnvironment;
import org.apache.flink.streaming.api.functions.co.KeyedCoProcessFunction;
import org.apache.flink.util.Collector;

import java.lang.reflect.Proxy;
import java.time.Duration;
import java.time.ZoneId;
import java.time.ZonedDateTime;
import java.util.ArrayList;
import java.util.Iterator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicLong;

/**
 * {@link RuleMatchFunction} 共享测试夹具：提供 MiniCluster 执行入口与直接驱动状态、
 * 定时器、Checkpoint 恢复和指标断言的轻量 Harness。
 */
final class FlinkRuleTestHarness {

    static final ObjectMapper MAPPER = new ObjectMapper();
    /** 2026-12-15（周二）10:00 Asia/Shanghai（工作日早盘基准时刻）。 */
    static final long BASE_TS = ZonedDateTime.of(2026, 12, 15, 10, 0, 0, 0,
            ZoneId.of("Asia/Shanghai")).toInstant().toEpochMilli();

    private FlinkRuleTestHarness() {}

    static RuleMsg rule(String id, long version, String op, RuleType type,
                        String condition, int cooldownSec) {
        return rule(id, version, op, Market.A_SHARE, "600519", type, condition, cooldownSec);
    }

    static RuleMsg rule(String id, long version, String op, Market market, String symbol,
                        RuleType type, String condition, int cooldownSec) {
        return RuleMsg.newBuilder()
                .setRuleId(id).setVersion(version).setOp(op)
                .setMarket(market).setSymbol(symbol)
                .setType(type).setCondition(condition).setCooldownSec(cooldownSec)
                .build();
    }

    static Tick tick(long ts, double last, double preClose) {
        return tick(Market.A_SHARE, "600519", ts, last, preClose, 0, 0, 1000, 10000);
    }

    static Tick tick(Market market, String symbol, long ts, double last, double preClose,
                     double high, double low, double volume, double amount) {
        return Tick.newBuilder()
                .setMarket(market).setSymbol(symbol).setExchange("SSE").setTimestampMs(ts)
                .setLastPrice(last).setPreClose(preClose).setHigh(high).setLow(low)
                .setVolume(volume).setAmount(amount)
                .setTraceId("0123456789abcdef0123456789abcdef")
                .build();
    }

    /** 在本地 Flink MiniCluster 中按序注入规则与行情流并收集全部 {@link AlertEvent}。 */
    static List<AlertEvent> runMiniCluster(List<RuleMsg> rules, List<Tick> ticks) throws Exception {
        StreamExecutionEnvironment env = StreamExecutionEnvironment.getExecutionEnvironment();
        env.setParallelism(1);
        env.setBufferTimeout(0);

        TypeInformation<RuleMsg> ruleType = ProtoTypeSerializer.typeInformation(RuleMsg.class);
        TypeInformation<Tick> tickType = ProtoTypeSerializer.typeInformation(Tick.class);
        TypeInformation<AlertEvent> alertType = ProtoTypeSerializer.typeInformation(AlertEvent.class);

        CompletableFuture<Void> rulesReady = new CompletableFuture<>();
        DataStream<RuleMsg> ruleStream = env.fromSource(
                OrderedTestSource.of(rules, rulesReady, null, 150L),
                WatermarkStrategy.<RuleMsg>noWatermarks().withIdleness(Duration.ofMillis(50)),
                "test-rules", ruleType);
        DataStream<Tick> tickStream = env.fromSource(
                OrderedTestSource.of(ticks, null, rulesReady, 0L),
                WatermarkStrategy.noWatermarks(),
                "test-ticks", tickType)
                .assignTimestampsAndWatermarks(
                        WatermarkStrategy.<Tick>forBoundedOutOfOrderness(Duration.ofMillis(1))
                                .withTimestampAssigner((t, ts) -> t.getTimestampMs()));

        return tickStream
                .keyBy(t -> t.getMarket().name() + ":" + t.getSymbol())
                .connect(ruleStream.keyBy(r -> r.getMarket().name() + ":" + r.getSymbol()))
                .process(new RuleMatchFunction(), alertType)
                .executeAndCollect("rule-match-test", 100);
    }

    static final class InMemoryMapState implements MapState<Object, Object> {
        private final Map<Object, Object> map = new LinkedHashMap<>();
        private final AtomicBoolean keyAvailable;
        final AtomicLong getCalls = new AtomicLong();
        final AtomicLong keysCalls = new AtomicLong();

        InMemoryMapState(AtomicBoolean keyAvailable) { this.keyAvailable = keyAvailable; }

        private void requireKey() {
            if (!keyAvailable.get()) {
                throw new NullPointerException("no current key set in keyed state backend");
            }
        }

        @Override public Object get(Object k) { requireKey(); getCalls.incrementAndGet(); return map.get(k); }
        @Override public void put(Object k, Object v) { requireKey(); map.put(k, v); }
        @Override public void putAll(Map<Object, Object> e) { requireKey(); map.putAll(e); }
        @Override public void remove(Object k) { requireKey(); map.remove(k); }
        @Override public boolean contains(Object k) { requireKey(); return map.containsKey(k); }
        @Override public Iterable<Map.Entry<Object, Object>> entries() { requireKey(); return map.entrySet(); }
        @Override public Iterable<Object> keys() { requireKey(); keysCalls.incrementAndGet(); return map.keySet(); }
        @Override public Iterable<Object> values() { requireKey(); return map.values(); }
        @Override public Iterator<Map.Entry<Object, Object>> iterator() { requireKey(); return map.entrySet().iterator(); }
        @Override public boolean isEmpty() { requireKey(); return map.isEmpty(); }
        @Override public void clear() { requireKey(); map.clear(); }
    }

    static final class InMemoryValueState<T> implements ValueState<T> {
        private T val;
        private final AtomicBoolean keyAvailable;

        InMemoryValueState(AtomicBoolean keyAvailable) { this.keyAvailable = keyAvailable; }

        private void requireKey() {
            if (!keyAvailable.get()) {
                throw new NullPointerException("no current key set in keyed state backend");
            }
        }

        @Override public T value() { requireKey(); return val; }
        @Override public void update(T value) { requireKey(); this.val = value; }
        @Override public void clear() { requireKey(); this.val = null; }
    }

    static final class InMemoryListState<T> implements ListState<T> {
        private final List<T> items = new ArrayList<>();

        @Override public Iterable<T> get() { return new ArrayList<>(items); }
        @Override public void add(T value) { items.add(value); }
        @Override public void update(List<T> values) { items.clear(); items.addAll(values); }
        @Override public void addAll(List<T> values) { items.addAll(values); }
        @Override public void clear() { items.clear(); }
    }

    static final class SimpleCounter implements Counter {
        private final AtomicLong count = new AtomicLong();

        @Override public void inc() { count.incrementAndGet(); }
        @Override public void inc(long n) { count.addAndGet(n); }
        @Override public void dec() { count.decrementAndGet(); }
        @Override public void dec(long n) { count.addAndGet(-n); }
        @Override public long getCount() { return count.get(); }
    }

    /** 轻量单算子驱动夹具：支持状态、定时器、指标与 Checkpoint 恢复断言。 */
    static final class DirectHarness {
        final RuleMatchFunction fn = new RuleMatchFunction();
        final AtomicBoolean keyAvailable = new AtomicBoolean(false);
        final Map<String, InMemoryMapState> keyedStates = new ConcurrentHashMap<>();
        final Map<String, InMemoryValueState<Object>> valueStates = new ConcurrentHashMap<>();
        final Map<String, InMemoryListState<?>> operatorStates = new ConcurrentHashMap<>();
        final Map<String, Counter> counters = new ConcurrentHashMap<>();
        final Map<String, Gauge<?>> gauges = new ConcurrentHashMap<>();
        final AtomicLong registeredTimer = new AtomicLong(-1L);
        final List<AlertEvent> collected = new ArrayList<>();
        final Collector<AlertEvent> collector = new Collector<>() {
            @Override public void collect(AlertEvent record) { collected.add(record); }
            @Override public void close() {}
        };

        void initAndOpen(boolean restored) throws Exception { initAndOpen(restored, null); }

        void initAndOpen(boolean restored, Map<String, InMemoryListState<?>> restoredOpStates)
                throws Exception {
            if (restoredOpStates != null) {
                operatorStates.putAll(restoredOpStates);
            }
            ClassLoader cl = DirectHarness.class.getClassLoader();
            OperatorStateStore opStore = (OperatorStateStore) Proxy.newProxyInstance(
                    cl, new Class<?>[]{OperatorStateStore.class}, (p, m, a) ->
                            "getListState".equals(m.getName())
                                    ? operatorStates.computeIfAbsent(
                                            ((ListStateDescriptor<?>) a[0]).getName(),
                                            k -> new InMemoryListState<>())
                                    : null);
            FunctionInitializationContext initCtx = (FunctionInitializationContext) Proxy.newProxyInstance(
                    cl, new Class<?>[]{FunctionInitializationContext.class}, (p, m, a) ->
                            "isRestored".equals(m.getName()) ? restored
                                    : "getOperatorStateStore".equals(m.getName()) ? opStore : null);
            fn.initializeState(initCtx);

            MetricGroup mg = (MetricGroup) Proxy.newProxyInstance(
                    cl, new Class<?>[]{OperatorMetricGroup.class}, (p, m, a) -> switch (m.getName()) {
                        case "counter" -> a.length == 1
                                ? counters.computeIfAbsent((String) a[0], k -> new SimpleCounter()) : a[1];
                        case "gauge" -> { gauges.put((String) a[0], (Gauge<?>) a[1]); yield a[1]; }
                        case "toString" -> "fake-metric-group";
                        case "hashCode" -> System.identityHashCode(p);
                        case "equals" -> p == a[0];
                        default -> null;
                    });
            RuntimeContext rc = (RuntimeContext) Proxy.newProxyInstance(
                    cl, new Class<?>[]{RuntimeContext.class}, (p, m, a) -> switch (m.getName()) {
                        case "getMapState" -> keyedStates.computeIfAbsent(
                                ((MapStateDescriptor<?, ?>) a[0]).getName(),
                                k -> new InMemoryMapState(keyAvailable));
                        case "getState" -> valueStates.computeIfAbsent(
                                ((ValueStateDescriptor<?>) a[0]).getName(),
                                k -> new InMemoryValueState<>(keyAvailable));
                        case "getMetricGroup" -> mg;
                        case "toString" -> "fake-runtime-context";
                        case "hashCode" -> System.identityHashCode(p);
                        case "equals" -> p == a[0];
                        default -> null;
                    });
            fn.setRuntimeContext(rc);
            keyAvailable.set(false);
            fn.open(new OpenContext() {});
            keyAvailable.set(true);
        }

        void snapshot() throws Exception {
            FunctionSnapshotContext snapCtx = (FunctionSnapshotContext) Proxy.newProxyInstance(
                    DirectHarness.class.getClassLoader(),
                    new Class<?>[]{FunctionSnapshotContext.class},
                    (p, m, a) -> "getCheckpointId".equals(m.getName()) ? 1L : 0L);
            fn.snapshotState(snapCtx);
        }

        KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent>.Context context(String key) {
            TimerService ts = new TimerService() {
                @Override public long currentProcessingTime() { return 0; }
                @Override public long currentWatermark() { return BASE_TS; }
                @Override public void registerProcessingTimeTimer(long time) {}
                @Override public void registerEventTimeTimer(long time) { registeredTimer.set(time); }
                @Override public void deleteProcessingTimeTimer(long time) {}
                @Override public void deleteEventTimeTimer(long time) {}
            };
            return fn.new Context() {
                @Override public Long timestamp() { return BASE_TS; }
                @Override public TimerService timerService() { return ts; }
                @Override public <X> void output(org.apache.flink.util.OutputTag<X> tag, X val) {}
                @Override public String getCurrentKey() { return key; }
            };
        }

        @SuppressWarnings("unchecked")
        Gauge<Integer> activeGauge() { return (Gauge<Integer>) gauges.get("ruleActiveRules"); }
    }
}
