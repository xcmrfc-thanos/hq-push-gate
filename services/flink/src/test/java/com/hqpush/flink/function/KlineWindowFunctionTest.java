package com.hqpush.flink.function;

import com.hqpush.contract.hqv1.Kline;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.Tick;
import org.apache.flink.api.common.eventtime.WatermarkStrategy;
import org.apache.flink.streaming.api.datastream.DataStream;
import org.apache.flink.streaming.api.environment.StreamExecutionEnvironment;
import org.junit.jupiter.api.Test;

import java.time.Duration;
import java.time.ZoneId;
import java.time.ZonedDateTime;
import java.util.Comparator;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;

/**
 * KlineWindowFunction 状态机边界测试（本地 MiniCluster，零新增依赖）。
 * 覆盖乱序不截断、乱序不暴增量、冷启动基线、跨交易日重置与窗内乱序 OHLC。
 */
class KlineWindowFunctionTest {

    private static final long MINUTE0 = 1788505080000L; // 对齐分钟的事件时间基点

    private static Tick tick(long tsMs, double price, double vol, double amount) {
        return Tick.newBuilder()
                .setMarket(Market.A_SHARE)
                .setSymbol("600519")
                .setExchange("SSE")
                .setTimestampMs(tsMs)
                .setLastPrice(price)
                .setVolume(vol)
                .setAmount(amount)
                .build();
    }

    private static List<Kline> run(List<Tick> ticks, boolean baselineOnFirstTick) throws Exception {
        StreamExecutionEnvironment env = StreamExecutionEnvironment.getExecutionEnvironment();
        env.setParallelism(1);
        DataStream<Tick> source = env.fromCollection(ticks)
                .assignTimestampsAndWatermarks(
                        WatermarkStrategy.<Tick>forBoundedOutOfOrderness(Duration.ofSeconds(5))
                                .withTimestampAssigner((t, ts) -> t.getTimestampMs()));
        return source
                .keyBy(t -> t.getMarket() + ":" + t.getSymbol())
                .process(new KlineWindowFunction(baselineOnFirstTick))
                .executeAndCollect("kline-window-it", 100);
    }

    /** 用例 1：T+1 分钟第 1 秒先到、T 分钟第 58 秒后到（watermark 未越过 T 分钟），不提前截断。 */
    @Test
    void outOfOrderAcrossMinutesDoesNotTruncateEarly() throws Exception {
        long minute1 = MINUTE0 + 60_000L;
        List<Kline> bars = run(List.of(
                tick(MINUTE0 + 10_000L, 10.0, 100, 1_000),
                tick(minute1 + 1_000L, 12.0, 130, 1_300),
                tick(MINUTE0 + 58_000L, 11.0, 120, 1_200)
        ), false);

        assertEquals(2, bars.size());
        bars.sort(Comparator.comparingLong(Kline::getBeginTsMs));
        Kline b0 = bars.get(0);
        assertEquals(MINUTE0, b0.getBeginTsMs());
        assertEquals(10.0, b0.getOpen());
        assertEquals(11.0, b0.getClose(), "T 分钟 K 线应包含第 58 秒价格作为 close");
        assertEquals(MINUTE0 + 60_000L, bars.get(1).getBeginTsMs());
        assertEquals(12.0, bars.get(1).getClose());
    }

    /** 用例 2：同日乱序回落不暴增量，且不回退基线。 */
    @Test
    void sameDayOutOfOrderDoesNotInflateVolume() throws Exception {
        List<Tick> ticks = List.of(
                tick(MINUTE0 + 1_000L, 10.0, 1_000, 10_000),
                tick(MINUTE0 + 2_000L, 10.2, 1_200, 12_000),
                tick(MINUTE0 + 500L, 10.1, 1_150, 11_500)
        );

        List<Kline> legacy = run(ticks, false);
        assertEquals(1, legacy.size());
        assertEquals(1_200.0, legacy.get(0).getVolume(), "baselineOnFirstTick=false 单分钟总量应为 1200");
        assertEquals(12_000.0, legacy.get(0).getAmount());

        List<Kline> baseline = run(ticks, true);
        assertEquals(1, baseline.size());
        assertEquals(200.0, baseline.get(0).getVolume(), "baselineOnFirstTick=true 单分钟总量应为 200");
    }

    /** 用例 3：盘中冷启动基线模式，首笔只建基线不产生增量。 */
    @Test
    void coldStartBaselineModeCountsOnlyDelta() throws Exception {
        List<Kline> bars = run(List.of(
                tick(MINUTE0 + 1_000L, 10.0, 500_000, 5_000_000),
                tick(MINUTE0 + 2_000L, 10.1, 500_300, 5_003_000)
        ), true);

        assertEquals(1, bars.size());
        assertEquals(300.0, bars.get(0).getVolume());
        assertEquals(3_000.0, bars.get(0).getAmount());
    }

    /** 用例 4：跨交易日累计量重置，次日首笔小累计值直接作为当日增量。 */
    @Test
    void crossTradingDayResetsCumulativeBaseline() throws Exception {
        ZoneId shanghai = ZoneId.of("Asia/Shanghai");
        long day1 = ZonedDateTime.of(2025, 1, 2, 14, 59, 10, 0, shanghai)
                .toInstant().toEpochMilli();
        long day2 = ZonedDateTime.of(2025, 1, 3, 9, 31, 10, 0, shanghai)
                .toInstant().toEpochMilli();

        List<Kline> bars = run(List.of(
                tick(day1, 10.0, 500_300, 5_003_000),
                tick(day2, 10.5, 800, 8_400)
        ), false);

        assertEquals(2, bars.size());
        bars.sort(Comparator.comparingLong(Kline::getBeginTsMs));
        Kline nextDayBar = bars.get(1);
        assertEquals(800.0, nextDayBar.getVolume(), "次日首根 K 线 volume 应为 800");
        assertEquals(10.5, nextDayBar.getOpen());
    }

    /** 用例 5：窗内乱序不覆写 close，open/close 由事件时间首末笔决定。 */
    @Test
    void inWindowOutOfOrderPreservesOpenAndClose() throws Exception {
        List<Kline> bars = run(List.of(
                tick(MINUTE0 + 50_000L, 11.0, 100, 1_100),
                tick(MINUTE0 + 10_000L, 10.0, 90, 990)
        ), false);

        assertEquals(1, bars.size());
        Kline bar = bars.get(0);
        assertEquals(10.0, bar.getOpen());
        assertEquals(11.0, bar.getClose());
        assertEquals(11.0, bar.getHigh());
        assertEquals(10.0, bar.getLow());
    }
}
