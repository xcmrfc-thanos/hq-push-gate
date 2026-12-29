package com.hqpush.flink.function;

import com.hqpush.contract.hqv1.Kline;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.Tick;
import com.hqpush.flink.serde.ProtoTypeSerializer;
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
 * {@link KlineWindowFunction} 状态机边界测试（本地 MiniCluster）。
 *
 * <p>覆盖跨分钟乱序不截断且成交量归属正确、同日乱序不暴增量、默认冷启动基线、
 * 跨交易日重置、窗内乱序 OHLC 与未知 Market 枚举值安全透传。</p>
 */
class KlineWindowFunctionTest {

    private static final long MINUTE0 = 1788505080000L;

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

    private static List<Kline> run(List<Tick> ticks, KlineWindowFunction fn) throws Exception {
        StreamExecutionEnvironment env = StreamExecutionEnvironment.getExecutionEnvironment();
        env.setParallelism(1);
        DataStream<Tick> source = env
                .fromData(ticks, ProtoTypeSerializer.typeInformation(Tick.class))
                .assignTimestampsAndWatermarks(
                        WatermarkStrategy.<Tick>forBoundedOutOfOrderness(Duration.ofSeconds(5))
                                .withTimestampAssigner((t, ts) -> t.getTimestampMs()));
        return source
                .keyBy(t -> t.getMarketValue() + ":" + t.getSymbol())
                .process(fn)
                .returns(ProtoTypeSerializer.typeInformation(Kline.class))
                .executeAndCollect("kline-window-it", 100);
    }

    private static List<Kline> run(List<Tick> ticks, boolean baselineOnFirstTick) throws Exception {
        return run(ticks, new KlineWindowFunction(baselineOnFirstTick));
    }

    /** 跨分钟乱序（T+1 第 1s 先到、T 第 58s 后到）既不截断也不错配成交量。 */
    @Test
    void outOfOrderAcrossMinutesPreservesOhlcAndAttributesVolumeAccurately() throws Exception {
        long minute1 = MINUTE0 + 60_000L;
        List<Tick> ticks = List.of(
                tick(MINUTE0 + 10_000L, 10.0, 100, 1_000),
                tick(minute1 + 1_000L, 12.0, 130, 1_300),
                tick(MINUTE0 + 58_000L, 11.0, 120, 1_200)
        );

        List<Kline> fullBars = run(ticks, false);
        assertEquals(2, fullBars.size());
        fullBars.sort(Comparator.comparingLong(Kline::getBeginTsMs));
        Kline b0 = fullBars.get(0);
        Kline b1 = fullBars.get(1);
        assertEquals(MINUTE0, b0.getBeginTsMs());
        assertEquals(10.0, b0.getOpen());
        assertEquals(11.0, b0.getClose());
        assertEquals(120.0, b0.getVolume(), "T 分钟成交量应包含迟到但未越过水位线的第 58s Tick");
        assertEquals(1_200.0, b0.getAmount());
        assertEquals(minute1, b1.getBeginTsMs());
        assertEquals(12.0, b1.getClose());
        assertEquals(10.0, b1.getVolume(), "T+1 分钟成交量应为 130-120=10，不吞并 T 分钟增量");
        assertEquals(100.0, b1.getAmount());

        List<Kline> baselineBars = run(ticks, true);
        baselineBars.sort(Comparator.comparingLong(Kline::getBeginTsMs));
        assertEquals(20.0, baselineBars.get(0).getVolume(), "冷启动基线模式下 T 分钟增量 120-100=20");
        assertEquals(10.0, baselineBars.get(1).getVolume(), "冷启动基线模式下 T+1 分钟增量 130-120=10");
    }

    /** 同日乱序回落不暴增量，且不回退基线。 */
    @Test
    void sameDayOutOfOrderDoesNotInflateVolume() throws Exception {
        List<Tick> ticks = List.of(
                tick(MINUTE0 + 1_000L, 10.0, 1_000, 10_000),
                tick(MINUTE0 + 2_000L, 10.2, 1_200, 12_000),
                tick(MINUTE0 + 500L, 10.1, 1_150, 11_500)
        );

        List<Kline> full = run(ticks, false);
        assertEquals(1, full.size());
        assertEquals(1_200.0, full.get(0).getVolume());
        assertEquals(12_000.0, full.get(0).getAmount());

        List<Kline> baseline = run(ticks, true);
        assertEquals(1, baseline.size());
        assertEquals(200.0, baseline.get(0).getVolume());
    }

    /** 无参构造默认开启冷启动首笔基线模式（baselineOnFirstTick=true）。 */
    @Test
    void defaultConstructorEnablesColdStartBaselineMode() throws Exception {
        List<Kline> bars = run(List.of(
                tick(MINUTE0 + 1_000L, 10.0, 500_000, 5_000_000),
                tick(MINUTE0 + 2_000L, 10.1, 500_300, 5_003_000)
        ), new KlineWindowFunction());

        assertEquals(1, bars.size());
        assertEquals(300.0, bars.get(0).getVolume());
        assertEquals(3_000.0, bars.get(0).getAmount());
    }

    /** 跨交易日累计量重置，次日首笔小累计值直接作为当日增量。 */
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
        ), true);

        assertEquals(2, bars.size());
        bars.sort(Comparator.comparingLong(Kline::getBeginTsMs));
        Kline nextDayBar = bars.get(1);
        assertEquals(800.0, nextDayBar.getVolume(), "次日首根 K 线 volume 应为 800");
        assertEquals(10.5, nextDayBar.getOpen());
    }

    /** 窗内乱序不覆写 close，open/close 由事件时间首末笔决定。 */
    @Test
    void inWindowOutOfOrderPreservesOpenAndClose() throws Exception {
        List<Kline> bars = run(List.of(
                tick(MINUTE0 + 50_000L, 11.0, 100, 1_100),
                tick(MINUTE0 + 10_000L, 10.0, 90, 990)
        ), true);

        assertEquals(1, bars.size());
        Kline bar = bars.get(0);
        assertEquals(10.0, bar.getOpen());
        assertEquals(11.0, bar.getClose());
        assertEquals(11.0, bar.getHigh());
        assertEquals(10.0, bar.getLow());
        assertEquals(10.0, bar.getVolume());
    }

    /** 未知 Market 枚举值使用 setMarketValue 透传，不触发空指针异常。 */
    @Test
    void unknownMarketEnumValueDoesNotThrowNpe() throws Exception {
        Tick unknownMarketTick = Tick.newBuilder()
                .setMarketValue(99)
                .setSymbol("FUT-01")
                .setExchange("TEST")
                .setTimestampMs(MINUTE0 + 1_000L)
                .setLastPrice(42.0)
                .setVolume(10)
                .setAmount(420)
                .build();

        List<Kline> bars = run(List.of(unknownMarketTick), new KlineWindowFunction());
        assertEquals(1, bars.size());
        assertEquals(99, bars.get(0).getMarketValue());
    }
}
