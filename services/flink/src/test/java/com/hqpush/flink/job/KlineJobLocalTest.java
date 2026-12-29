package com.hqpush.flink.job;

import com.hqpush.contract.hqv1.Kline;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.Tick;
import com.hqpush.flink.serde.ProtoTypeSerializer;
import org.apache.flink.api.common.eventtime.WatermarkStrategy;
import org.apache.flink.streaming.api.datastream.DataStream;
import org.apache.flink.streaming.api.environment.StreamExecutionEnvironment;
import org.junit.jupiter.api.Test;

import java.util.Comparator;
import java.util.List;
import java.util.stream.Collectors;

import static org.junit.jupiter.api.Assertions.assertEquals;

/**
 * {@link KlineJob} 聚合段本地运行验证（MiniCluster，无 Kafka 依赖）：
 * 有界集合 -> 1m 窗口聚合 -> 校验 OHLCV、冷启动默认基线、{@code begin_ts} 与 {@code trace_id} 透传。
 */
class KlineJobLocalTest {

    private static Tick tick(String symbol, long tsMs, double price, double vol, double amount) {
        return Tick.newBuilder()
                .setMarket(Market.A_SHARE)
                .setSymbol(symbol)
                .setExchange("SSE")
                .setTimestampMs(tsMs)
                .setLastPrice(price)
                .setVolume(vol)
                .setAmount(amount)
                .build();
    }

    private static List<Kline> run(List<Tick> ticks) throws Exception {
        StreamExecutionEnvironment env = StreamExecutionEnvironment.getExecutionEnvironment();
        env.setParallelism(1);
        DataStream<Tick> source = env
                .fromData(ticks, ProtoTypeSerializer.typeInformation(Tick.class))
                .assignTimestampsAndWatermarks(
                        WatermarkStrategy.<Tick>forMonotonousTimestamps()
                                .withTimestampAssigner((t, ts) -> t.getTimestampMs()));
        return KlineJob.buildKlines(source).executeAndCollect("kline-it", 100);
    }

    @Test
    void aggregatesOneMinuteWindowWithDefaultBaseline() throws Exception {
        long minute0 = 1788505080000L;
        long minute1 = minute0 + 60_000;
        List<Kline> bars = run(List.of(
                tick("600519", minute0 + 1_000, 10.0, 100, 1_000),
                tick("600519", minute0 + 20_000, 12.0, 300, 3_000),
                tick("600519", minute0 + 40_000, 9.0, 600, 5_000),
                tick("600519", minute1 + 1_000, 11.0, 650, 5_500)
        ));

        assertEquals(2, bars.size());
        bars.sort(Comparator.comparingLong(Kline::getBeginTsMs));

        Kline b0 = bars.get(0);
        assertEquals(minute0, b0.getBeginTsMs());
        assertEquals(10.0, b0.getOpen());
        assertEquals(12.0, b0.getHigh());
        assertEquals(9.0, b0.getLow());
        assertEquals(9.0, b0.getClose());
        assertEquals(500.0, b0.getVolume()); // 默认 baselineOnFirstTick=true：600-100
        assertEquals(4_000.0, b0.getAmount());
        assertEquals(1, b0.getPeriodMin());
        assertEquals("600519", b0.getSymbol());

        Kline b1 = bars.get(1);
        assertEquals(minute1, b1.getBeginTsMs());
        assertEquals(11.0, b1.getClose());
        assertEquals(50.0, b1.getVolume()); // 第二窗累计差：650-600
        assertEquals(500.0, b1.getAmount());
    }

    @Test
    void propagatesLastTickTraceIdToKline() throws Exception {
        long minute0 = 1788505080000L;
        Tick first = Tick.newBuilder()
                .setMarket(Market.A_SHARE).setSymbol("600519").setExchange("SSE")
                .setTimestampMs(minute0 + 1_000).setLastPrice(10.0).setVolume(100).setAmount(1_000)
                .setTraceId("0123456789abcdef0123456789abcdef").build();
        Tick second = Tick.newBuilder()
                .setMarket(Market.A_SHARE).setSymbol("600519").setExchange("SSE")
                .setTimestampMs(minute0 + 2_000).setLastPrice(10.5).setVolume(200).setAmount(2_000)
                .setTraceId("fedcba9876543210fedcba9876543210").build();
        List<Kline> bars = run(List.of(first, second));
        assertEquals(1, bars.size());
        assertEquals("fedcba9876543210fedcba9876543210", bars.get(0).getTraceId());
    }

    @Test
    void separatesSymbolsIntoIndependentWindows() throws Exception {
        long minute0 = 1788505080000L;
        List<Kline> bars = run(List.of(
                tick("600519", minute0 + 1_000, 10.0, 100, 1_000),
                tick("000001", minute0 + 2_000, 20.0, 10, 200),
                tick("600519", minute0 + 3_000, 10.5, 200, 2_050)
        ));

        assertEquals(2, bars.size());
        var bySym = bars.stream().collect(Collectors.toMap(Kline::getSymbol, k -> k));
        assertEquals(100.0, bySym.get("600519").getVolume());
        assertEquals(20.0, bySym.get("000001").getOpen());
        assertEquals(0.0, bySym.get("000001").getVolume());
    }
}
