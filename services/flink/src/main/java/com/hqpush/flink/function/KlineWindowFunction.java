package com.hqpush.flink.function;

import com.hqpush.contract.hqv1.Kline;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.Tick;
import org.apache.flink.api.common.functions.OpenContext;
import org.apache.flink.api.common.state.MapState;
import org.apache.flink.api.common.state.MapStateDescriptor;
import org.apache.flink.api.common.state.ValueState;
import org.apache.flink.api.common.state.ValueStateDescriptor;
import org.apache.flink.metrics.Counter;
import org.apache.flink.streaming.api.functions.KeyedProcessFunction;
import org.apache.flink.util.Collector;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.slf4j.MDC;

import java.time.Instant;
import java.time.LocalDate;
import java.time.ZoneId;

/**
 * 1m K 线事件时间聚合（Tick.volume/amount 为累计值，docs/04 §1）。
 *
 * 状态机要点：
 * - 严格按 Watermark 闭窗：每个活跃分钟桶存入 {@code windowsState}，仅在
 *   {@code onTimer} 中发射并移除，绝不由下一分钟首笔 Tick 提前截断上一分钟；
 * - 迟到数据（watermark 已越过桶末尾）直接丢弃并计数；
 * - 乱序不破坏 OHLC：open 取事件时间最早、close 取事件时间最晚，high/low 取极值；
 * - 累计量差值：按市场时区识别新交易日，同日乱序回落不暴增也不回退基线；
 * - 可选 {@code baselineOnFirstTick}：冷启动首笔是否以当前累计量为基线（生产防盘中重启灌入）。
 */
public class KlineWindowFunction extends KeyedProcessFunction<String, Tick, Kline> {

    private static final long serialVersionUID = 1L;

    public static final long WINDOW_MS = 60_000L;

    private static final Logger LOG = LoggerFactory.getLogger(KlineWindowFunction.class);

    /** 冷启动首笔是否当作基线（true 时首笔增量记为 0）。默认 false 兼容既有本地测试。 */
    private final boolean baselineOnFirstTick;

    private transient MapState<Long, KlineAggregate.Acc> windowsState;
    private transient ValueState<LocalDate> lastTradingDate;
    private transient ValueState<Long> lastCumTs;
    private transient ValueState<Double> lastCumVol;
    private transient ValueState<Double> lastCumAmt;
    private transient Counter lateDroppedCounter;

    public KlineWindowFunction() {
        this(false);
    }

    public KlineWindowFunction(boolean baselineOnFirstTick) {
        this.baselineOnFirstTick = baselineOnFirstTick;
    }

    @Override
    public void open(OpenContext openContext) {
        windowsState = getRuntimeContext().getMapState(
                new MapStateDescriptor<>("kline-windows", Long.class, KlineAggregate.Acc.class));
        lastTradingDate = getRuntimeContext().getState(
                new ValueStateDescriptor<>("kline-last-trading-date", LocalDate.class));
        lastCumTs = getRuntimeContext().getState(
                new ValueStateDescriptor<>("kline-last-cum-ts", Long.class));
        lastCumVol = getRuntimeContext().getState(
                new ValueStateDescriptor<>("kline-last-cum-vol", Double.class));
        lastCumAmt = getRuntimeContext().getState(
                new ValueStateDescriptor<>("kline-last-cum-amt", Double.class));
        lateDroppedCounter = getRuntimeContext().getMetricGroup().counter("klineLateDropped");
    }

    @Override
    public void processElement(Tick tick, Context ctx, Collector<Kline> out) throws Exception {
        String traceId = tick.getTraceId();
        if (traceId != null && !traceId.isEmpty()) {
            MDC.put("trace_id", traceId);
        }
        try {
            long ts = tick.getTimestampMs();
            long windowStart = Math.floorDiv(ts, WINDOW_MS) * WINDOW_MS;
            long windowEnd = windowStart + WINDOW_MS - 1;

            // 迟到数据安全丢弃：watermark 已越过该窗口末尾，绝不重建已闭合窗口。
            if (ctx.timerService().currentWatermark() > windowEnd) {
                lateDroppedCounter.inc();
                LOG.debug("drop late tick symbol={} ts={} windowStart={} wm={}",
                        tick.getSymbol(), ts, windowStart, ctx.timerService().currentWatermark());
                return;
            }

            KlineAggregate.Acc acc = windowsState.get(windowStart);
            if (acc == null) {
                acc = new KlineAggregate.Acc();
                acc.seen = true;
                acc.market = tick.getMarketValue();
                acc.symbol = tick.getSymbol();
                acc.beginTsMs = windowStart;
                acc.openTs = ts;
                acc.closeTs = ts;
                acc.open = tick.getLastPrice();
                acc.high = tick.getLastPrice();
                acc.low = tick.getLastPrice();
                acc.close = tick.getLastPrice();
                acc.traceId = traceId == null ? "" : traceId;
                // 仅在 onTimer 中发射并移除桶
                ctx.timerService().registerEventTimeTimer(windowEnd);
            } else {
                double price = tick.getLastPrice();
                if (ts < acc.openTs) {
                    acc.openTs = ts;
                    acc.open = price;
                }
                if (ts >= acc.closeTs) {
                    acc.closeTs = ts;
                    acc.close = price;
                    acc.traceId = traceId == null ? "" : traceId;
                }
                acc.high = Math.max(acc.high, price);
                acc.low = Math.min(acc.low, price);
            }

            double[] delta = cumulativeDelta(tick, ts);
            acc.volume += delta[0];
            acc.amount += delta[1];
            windowsState.put(windowStart, acc);
        } finally {
            MDC.remove("trace_id");
        }
    }

    /**
     * 累计量/额差值状态机，返回 {deltaVolume, deltaAmount}。
     * 同日乱序回落时返回 0 且不回退基线。
     */
    private double[] cumulativeDelta(Tick tick, long ts) throws Exception {
        LocalDate curDate = toTradingDate(tick.getMarketValue(), ts);
        LocalDate lastDate = lastTradingDate.value();
        Double lastVol = lastCumVol.value();
        Double lastAmt = lastCumAmt.value();
        Long lastTs = lastCumTs.value();
        double tickVol = tick.getVolume();
        double tickAmt = tick.getAmount();

        double deltaV;
        double deltaA;
        if (lastVol == null) {
            // 情况 A：冷启动首笔
            if (baselineOnFirstTick) {
                deltaV = 0;
                deltaA = 0;
            } else {
                deltaV = tickVol;
                deltaA = tickAmt;
            }
            lastTradingDate.update(curDate);
            lastCumTs.update(ts);
            lastCumVol.update(tickVol);
            lastCumAmt.update(tickAmt);
        } else if (lastDate == null || curDate.isAfter(lastDate)) {
            // 情况 B：新交易日，累计值重置
            deltaV = tickVol;
            deltaA = tickAmt;
            lastTradingDate.update(curDate);
            lastCumTs.update(ts);
            lastCumVol.update(tickVol);
            lastCumAmt.update(tickAmt);
        } else if (lastTs != null && ts >= lastTs && tickVol >= lastVol) {
            // 情况 C：同日正常递增
            deltaV = tickVol - lastVol;
            deltaA = Math.max(0, tickAmt - (lastAmt == null ? 0 : lastAmt));
            lastTradingDate.update(curDate);
            lastCumTs.update(ts);
            lastCumVol.update(tickVol);
            lastCumAmt.update(tickAmt);
        } else {
            // 情况 D：同日乱序回落，增量记 0 且不回退基线
            deltaV = 0;
            deltaA = 0;
        }
        return new double[]{deltaV, deltaA};
    }

    private static LocalDate toTradingDate(int market, long ts) {
        ZoneId zone;
        Market m = Market.forNumber(market);
        if (m == Market.HK) {
            zone = ZoneId.of("Asia/Hong_Kong");
        } else if (m == Market.US) {
            zone = ZoneId.of("America/New_York");
        } else if (m == Market.CRYPTO) {
            zone = ZoneId.of("UTC");
        } else {
            zone = ZoneId.of("Asia/Shanghai");
        }
        return Instant.ofEpochMilli(ts).atZone(zone).toLocalDate();
    }

    @Override
    public void onTimer(long timestamp, OnTimerContext ctx, Collector<Kline> out) throws Exception {
        if (timestamp < WINDOW_MS - 1) {
            return;
        }
        long windowStart = timestamp - (WINDOW_MS - 1);
        KlineAggregate.Acc acc = windowsState.get(windowStart);
        if (acc == null) {
            return;
        }
        windowsState.remove(windowStart);
        if (!acc.seen) {
            return;
        }
        out.collect(Kline.newBuilder()
                .setMarket(Market.forNumber(acc.market))
                .setSymbol(acc.symbol)
                .setPeriodMin(KlineAggregate.PERIOD_MIN)
                .setBeginTsMs(windowStart)
                .setOpen(acc.open)
                .setHigh(acc.high)
                .setLow(acc.low)
                .setClose(acc.close)
                .setVolume(acc.volume)
                .setAmount(acc.amount)
                .setTraceId(acc.traceId == null ? "" : acc.traceId)
                .build());
    }
}
