package com.hqpush.flink.function;

import com.hqpush.contract.hqv1.AlertEvent;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.RuleMsg;
import com.hqpush.contract.hqv1.RuleType;
import com.hqpush.contract.hqv1.Tick;
import org.apache.flink.api.common.state.MapState;
import org.apache.flink.metrics.Counter;
import org.apache.flink.metrics.Gauge;
import org.apache.flink.streaming.api.functions.co.KeyedCoProcessFunction;
import org.junit.jupiter.api.Test;

import java.lang.reflect.Field;
import java.time.ZoneId;
import java.time.ZonedDateTime;
import java.util.Map;

import static com.hqpush.flink.function.FlinkRuleTestHarness.BASE_TS;
import static com.hqpush.flink.function.FlinkRuleTestHarness.rule;
import static com.hqpush.flink.function.FlinkRuleTestHarness.tick;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * {@link RuleMatchFunction} 生命周期、过期清理、Checkpoint 恢复与 Prometheus 指标单元测试。
 */
class RuleMatchLifecycleMetricsTest {

    @Test
    void onTimerCleansExpiredRuleAndConditionCache() throws Exception {
        FlinkRuleTestHarness.DirectHarness h = new FlinkRuleTestHarness.DirectHarness();
        h.initAndOpen(false);
        KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent>.Context ctx =
                h.context("A_SHARE:600519");

        long expireAt = BASE_TS + 5_000L;
        String cond = "{\"threshold\":10,\"expire_at\":" + expireAt + "}";
        h.fn.processElement2(rule("r-exp-clean", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0),
                ctx, h.collector);
        assertEquals(expireAt, h.registeredTimer.get(), "UPSERT 必须注册 expire_at 事件时间定时器");

        h.fn.processElement1(tick(BASE_TS, 11.0, 10.0), null, h.collector);
        assertEquals(1, h.collected.size());

        Field rulesField = RuleMatchFunction.class.getDeclaredField("rules");
        rulesField.setAccessible(true);
        MapState<?, ?> rulesState = (MapState<?, ?>) rulesField.get(h.fn);
        Field cacheField = RuleMatchFunction.class.getDeclaredField("conditionCache");
        cacheField.setAccessible(true);
        Map<?, ?> cache = (Map<?, ?>) cacheField.get(h.fn);
        assertFalse(rulesState.isEmpty());
        assertFalse(cache.isEmpty());

        h.fn.onTimer(expireAt, null, h.collector);

        assertTrue(rulesState.isEmpty(), "onTimer 必须清理过期规则");
        assertTrue(cache.isEmpty(), "onTimer 必须清理预编译条件缓存");
        Field deletedField = RuleMatchFunction.class.getDeclaredField("deletedVer");
        deletedField.setAccessible(true);
        @SuppressWarnings("unchecked")
        MapState<Object, Object> deletedState = (MapState<Object, Object>) deletedField.get(h.fn);
        assertTrue(deletedState.contains("r-exp-clean"), "过期清理后应写入删除版本墓碑");

        h.fn.processElement1(tick(expireAt + 1_000L, 12.0, 10.0), null, h.collector);
        assertEquals(1, h.collected.size());
    }

    @Test
    void registersPrometheusGaugeAndCounters() throws Exception {
        FlinkRuleTestHarness.DirectHarness h = new FlinkRuleTestHarness.DirectHarness();
        h.initAndOpen(false);
        Gauge<Integer> activeGauge = h.activeGauge();
        Counter hitCounter = h.counters.get("ruleHitTotal");
        Counter expiredCounter = h.counters.get("ruleExpiredCleanupTotal");
        assertNotNull(activeGauge, "必须注册活跃规则数 Gauge");
        assertNotNull(hitCounter, "必须注册命中总数 Counter");
        assertNotNull(expiredCounter, "必须注册过期清理总数 Counter");
        assertEquals(0, activeGauge.getValue());

        KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent>.Context ctx =
                h.context("A_SHARE:600519");
        long expireAt = BASE_TS + 5_000L;
        String cond = "{\"threshold\":10,\"expire_at\":" + expireAt + "}";
        h.fn.processElement2(rule("r-m1", 1, "UPSERT", RuleType.PRICE_ABOVE, cond, 0),
                ctx, h.collector);
        assertEquals(1, activeGauge.getValue());
        // 同规则版本更新不重复计数
        h.fn.processElement2(rule("r-m1", 2, "UPSERT", RuleType.PRICE_ABOVE, cond, 0),
                ctx, h.collector);
        assertEquals(1, activeGauge.getValue());
        h.fn.processElement2(rule("r-m2", 1, "UPSERT", RuleType.PRICE_ABOVE,
                "{\"threshold\":10}", 0), ctx, h.collector);
        assertEquals(2, activeGauge.getValue());

        h.fn.processElement1(tick(BASE_TS, 11.0, 10.0), null, h.collector);
        assertEquals(2, h.collected.size());
        assertEquals(2, hitCounter.getCount());

        h.fn.processElement2(rule("r-m2", 2, "DELETE", RuleType.PRICE_ABOVE,
                "{\"threshold\":10}", 0), ctx, h.collector);
        assertEquals(1, activeGauge.getValue());

        h.fn.onTimer(expireAt, null, h.collector);
        assertEquals(0, activeGauge.getValue());
        assertEquals(1, expiredCounter.getCount());
    }

    @Test
    void openDoesNotAccessKeyedStateAndRecoversGaugeFromCheckpoint() throws Exception {
        FlinkRuleTestHarness.DirectHarness first = new FlinkRuleTestHarness.DirectHarness();
        // initAndOpen 会在 open() 期间禁用 keyed state 访问，若调用 rules.keys() 将直接抛出 NPE
        first.initAndOpen(false);
        KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent>.Context ctx =
                first.context("A_SHARE:600519");

        first.fn.processElement2(rule("r-cp-1", 1, "UPSERT", RuleType.PRICE_ABOVE,
                "{\"threshold\":10}", 0), ctx, first.collector);
        first.fn.processElement2(rule("r-cp-2", 1, "UPSERT", RuleType.PRICE_ABOVE,
                "{\"threshold\":20}", 0), ctx, first.collector);
        assertEquals(2, first.activeGauge().getValue());

        first.snapshot();

        FlinkRuleTestHarness.DirectHarness restored = new FlinkRuleTestHarness.DirectHarness();
        restored.initAndOpen(true, first.operatorStates);
        assertEquals(2, restored.activeGauge().getValue(),
                "Checkpoint 恢复后 ruleActiveRules Gauge 必须还原精确活跃规则数");
    }

    @Test
    void zeroCooldownSameMillisecondGeneratesDistinctEventIds() throws Exception {
        FlinkRuleTestHarness.DirectHarness h = new FlinkRuleTestHarness.DirectHarness();
        h.initAndOpen(false);
        KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent>.Context ctx =
                h.context("A_SHARE:600519");
        h.fn.processElement2(rule("r-same-ms", 1, "UPSERT", RuleType.PRICE_ABOVE,
                "{\"threshold\":10}", 0), ctx, h.collector);

        h.fn.processElement1(tick(BASE_TS, 11.0, 10.0), null, h.collector);
        h.fn.processElement1(tick(BASE_TS, 11.1, 10.0), null, h.collector);
        assertEquals(2, h.collected.size());
        assertNotEquals(h.collected.get(0).getEventId(), h.collected.get(1).getEventId());
    }

    @Test
    void sessionLifecycleUsesMarketCalendarTimezone() throws Exception {
        FlinkRuleTestHarness.DirectHarness h = new FlinkRuleTestHarness.DirectHarness();
        h.initAndOpen(false);
        KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent>.Context ctx =
                h.context("US:AAPL");
        h.fn.processElement2(rule("r-us-open", 1, "UPSERT", Market.US, "AAPL",
                RuleType.PRICE_ABOVE, "{\"threshold\":100,\"session\":\"open\"}", 0),
                ctx, h.collector);

        long nyOpen = ZonedDateTime.of(2026, 12, 15, 10, 0, 0, 0,
                ZoneId.of("America/New_York")).toInstant().toEpochMilli();
        long nyPreMarket = ZonedDateTime.of(2026, 12, 15, 8, 0, 0, 0,
                ZoneId.of("America/New_York")).toInstant().toEpochMilli();

        h.fn.processElement1(tick(Market.US, "AAPL", nyPreMarket, 110.0, 100.0, 0, 0, 100, 10000),
                null, h.collector);
        assertTrue(h.collected.isEmpty(), "美股盘前不应触发 session=open 规则");

        h.fn.processElement1(tick(Market.US, "AAPL", nyOpen, 110.0, 100.0, 0, 0, 100, 10000),
                null, h.collector);
        assertEquals(1, h.collected.size(), "美股开盘时段应触发 session=open 规则");
    }

    @Test
    void spikeSlidingWindowIsPojoBoundedAndCleanedOnDeleteAndExpire() throws Exception {
        assertTrue(org.apache.flink.api.common.typeinfo.TypeInformation.of(SpikeSlidingWindow.class)
                        instanceof org.apache.flink.api.java.typeutils.PojoTypeInfo,
                "SpikeSlidingWindow 必须走 Flink PojoSerializer 零 Kryo 回退");

        SpikeSlidingWindow win = new SpikeSlidingWindow();
        for (int i = 0; i < SpikeSlidingWindow.MAX_SAMPLES + 128; i++) {
            win.add(BASE_TS + i * 10L, 10.0 + (i % 5) * 0.01);
        }
        assertEquals(SpikeSlidingWindow.MAX_SAMPLES, win.size(), "滑动窗口必须严格受 MAX_SAMPLES 内存上限约束");
        // 乱序插队仍保持时间升序且不越界
        win.add(BASE_TS + (SpikeSlidingWindow.MAX_SAMPLES + 100) * 10L + 5L, 9.5);
        assertEquals(SpikeSlidingWindow.MAX_SAMPLES, win.size());
        assertEquals(9.5, win.selectBaseline("up", 10.0), 1e-6);

        FlinkRuleTestHarness.DirectHarness h = new FlinkRuleTestHarness.DirectHarness();
        h.initAndOpen(false);
        KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent>.Context ctx = h.context("A_SHARE:600519");
        long expireAt = BASE_TS + 20_000L;
        h.fn.processElement2(rule("r-sp-del", 1, "UPSERT", RuleType.PCT_CHANGE,
                "{\"threshold\":5,\"direction\":\"up\",\"window_sec\":30}", 0), ctx, h.collector);
        h.fn.processElement2(rule("r-sp-exp", 1, "UPSERT", RuleType.PCT_CHANGE,
                "{\"threshold\":5,\"direction\":\"up\",\"window_sec\":30,\"expire_at\":" + expireAt + "}", 0),
                ctx, h.collector);
        h.fn.processElement1(tick(BASE_TS, 10.0, 10.0), null, h.collector);

        FlinkRuleTestHarness.InMemoryValueState<Object> spikeState = h.valueStates.get("spikeWindow");
        assertNotNull(spikeState);
        assertNotNull(spikeState.value(), "同标的共享 ValueState<SpikeSlidingWindow> 应在脉冲 tick 后建立");

        h.fn.processElement2(rule("r-sp-del", 2, "DELETE", RuleType.PCT_CHANGE,
                "{\"threshold\":5,\"direction\":\"up\",\"window_sec\":30}", 0), ctx, h.collector);
        assertNotNull(spikeState.value(), "尚有 r-sp-exp 存活时共享滑动窗不得提前清空");

        h.fn.onTimer(expireAt, null, h.collector);
        assertEquals(null, spikeState.value(), "最后一条脉冲规则过期后必须清空共享滑动窗状态");
    }

    @Test
    void hotPathSkipsUnusedStateReadsAndSharesSpikeWindowAcrossRules() throws Exception {
        FlinkRuleTestHarness.DirectHarness h = new FlinkRuleTestHarness.DirectHarness();
        h.initAndOpen(false);
        KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent>.Context ctx = h.context("A_SHARE:600519");

        // 非 once 标准规则未命中时不得读取 onceFired 或 lastTrigger
        h.fn.processElement2(rule("r-std", 1, "UPSERT", RuleType.PRICE_ABOVE, "{\"threshold\":100}", 60),
                ctx, h.collector);
        h.fn.processElement1(tick(BASE_TS, 10.0, 10.0), null, h.collector);
        assertEquals(0L, h.keyedStates.get("onceFired").getCalls.get(), "非 once 规则不得读 onceFired");
        assertEquals(0L, h.keyedStates.get("lastTrigger").getCalls.get(), "未命中标准规则不得读 lastTrigger");

        // once 规则存储 ruleId -> version，删除时 O(1) 移除不扫描 onceFired.keys()
        h.fn.processElement2(rule("r-once", 3, "UPSERT", RuleType.PRICE_ABOVE,
                "{\"threshold\":5,\"once\":true}", 0), ctx, h.collector);
        h.fn.processElement1(tick(BASE_TS + 1_000L, 10.0, 10.0), null, h.collector);
        assertEquals(3L, h.keyedStates.get("onceFired").get("r-once"));
        h.fn.processElement2(rule("r-once", 4, "DELETE", RuleType.PRICE_ABOVE,
                "{\"threshold\":5,\"once\":true}", 0), ctx, h.collector);
        assertFalse(h.keyedStates.get("onceFired").contains("r-once"));
        assertEquals(0L, h.keyedStates.get("onceFired").keysCalls.get(), "clearRuleState 禁止扫描 onceFired.keys()");

        // 同标的两条不同 window_sec/threshold 的脉冲规则共享单窗互不干扰，且触发后平盘不重复误报
        h.collected.clear();
        h.fn.processElement2(rule("r-sp-2pct", 1, "UPSERT", RuleType.PCT_CHANGE,
                "{\"threshold\":2,\"direction\":\"up\",\"window_sec\":30}", 0), ctx, h.collector);
        h.fn.processElement2(rule("r-sp-5pct", 1, "UPSERT", RuleType.PCT_CHANGE,
                "{\"threshold\":5,\"direction\":\"up\",\"window_sec\":60}", 0), ctx, h.collector);
        h.fn.processElement1(tick(BASE_TS + 10_000L, 10.0, 10.0), null, h.collector);
        h.fn.processElement1(tick(BASE_TS + 20_000L, 10.25, 10.0), null, h.collector); // +2.5% -> 命中 2%
        assertEquals(1, h.collected.size());
        assertEquals("r-sp-2pct", h.collected.get(0).getRuleId());
        h.fn.processElement1(tick(BASE_TS + 21_000L, 10.25, 10.0), null, h.collector); // 平盘不重复触发
        assertEquals(1, h.collected.size());
        h.fn.processElement1(tick(BASE_TS + 50_000L, 10.6, 10.0), null, h.collector); // 相对 t=10s 40s 内 +6% -> 命中 5% 和 2%
        assertTrue(h.collected.stream().anyMatch(e -> "r-sp-5pct".equals(e.getRuleId())));
    }
}
