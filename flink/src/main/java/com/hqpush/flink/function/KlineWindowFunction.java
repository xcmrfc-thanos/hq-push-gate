package com.hqpush.flink.function;

import com.hqpush.contract.hqv1.Kline;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.Tick;
import org.apache.flink.api.common.state.ValueState;
import org.apache.flink.api.common.state.ValueStateDescriptor;
import org.apache.flink.configuration.Configuration;
import org.apache.flink.streaming.api.functions.KeyedProcessFunction;
import org.apache.flink.util.Collector;
import org.slf4j.MDC;

/**
 * 1m K 线事件时间聚合（Tick.volume/amount 为累计值，docs/04 §1）。
 *
 * 与旧 KlineAggregate 的关键差异：不再对累计量/额做窗口内求和，而是按每个标的维护
 * 上一次累计值，窗口内累加相邻快照差值（新交易日累计值回落时以当前累计值为当日增量），
 * 跨窗口保留基准值，避免分钟成交量/额被成倍放大。
 *
 * 事件时间定时器在每个自然分钟边界关闭 bar；迟到超过 watermark 的 tick 丢弃。
 */
public class KlineWindowFunction extends KeyedProcessFunction<String, Tick, Kline> {

    public static final long WINDOW_MS = 60_000L;

    private transient ValueState<KlineAggregate.Acc> bar;
    private transient ValueState<Long> barStart;
    private transient ValueState<Long> lastClosedStart;
    private transient ValueState<Double> lastCumVolume;
    private transient ValueState<Double> lastCumAmount;
    private transient ValueState<Boolean> hasLastCum;

    @Override
    public void open(Configuration parameters) {
        bar = getRuntimeContext().getState(
                new ValueStateDescriptor<>("kline-bar", KlineAggregate.Acc.class));
        barStart = getRuntimeContext().getState(
                new ValueStateDescriptor<>("kline-bar-start", Long.class));
        lastClosedStart = getRuntimeContext().getState(
                new ValueStateDescriptor<>("kline-last-closed", Long.class));
        lastCumVolume = getRuntimeContext().getState(
                new ValueStateDescriptor<>("kline-last-cum-volume", Double.class));
        lastCumAmount = getRuntimeContext().getState(
                new ValueStateDescriptor<>("kline-last-cum-amount", Double.class));
        hasLastCum = getRuntimeContext().getState(
                new ValueStateDescriptor<>("kline-has-last-cum", Boolean.class));
    }

    @Override
    public void processElement(Tick tick, Context ctx, Collector<Kline> out) throws Exception {
        long ts = tick.getTimestampMs();
        long windowStart = Math.floorDiv(ts, WINDOW_MS) * WINDOW_MS;
        Long closed = lastClosedStart.value();
        if (closed != null && windowStart <= closed) {
            return; // 窗口已闭合：迟到 tick 丢弃（避免污染已输出 bar）
        }
        Long curStart = barStart.value();
        if (curStart == null) {
            startBar(ctx, windowStart);
        } else if (windowStart > curStart) {
            emit(ctx, curStart, out);
            if (closed != null && windowStart <= closed) {
                return;
            }
            startBar(ctx, windowStart);
        } else if (windowStart < curStart) {
            return;
        }

        KlineAggregate.Acc acc = bar.value();
        if (acc == null) {
            startBar(ctx, windowStart);
            acc = bar.value();
        }
        if (!acc.seen) {
            acc.seen = true;
            acc.market = tick.getMarketValue();
            acc.symbol = tick.getSymbol();
            acc.open = tick.getLastPrice();
            acc.high = tick.getLastPrice();
            acc.low = tick.getLastPrice();
        }
        acc.close = tick.getLastPrice();
        acc.high = Math.max(acc.high, tick.getLastPrice());
        acc.low = Math.min(acc.low, tick.getLastPrice());
        if (tick.getTraceId() != null && !tick.getTraceId().isEmpty()) {
            acc.traceId = tick.getTraceId();
            MDC.put("trace_id", tick.getTraceId());
        }

        Double prevV = lastCumVolume.value();
        Double prevA = lastCumAmount.value();
        boolean had = Boolean.TRUE.equals(hasLastCum.value());
        double deltaV = tick.getVolume();
        double deltaA = tick.getAmount();
        if (had && prevV != null && prevA != null) {
            double dv = tick.getVolume() - prevV;
            double da = tick.getAmount() - prevA;
            // 累计值回落通常表示进入新交易日：以当前累计值作为新交易日已成交量/额
            deltaV = dv >= 0 ? dv : tick.getVolume();
            deltaA = da >= 0 ? da : tick.getAmount();
        }
        acc.volume += deltaV;
        acc.amount += deltaA;
        lastCumVolume.update(tick.getVolume());
        lastCumAmount.update(tick.getAmount());
        hasLastCum.update(true);
        bar.update(acc);
    }

    private void startBar(Context ctx, long windowStart) throws Exception {
        KlineAggregate.Acc acc = new KlineAggregate.Acc();
        acc.market = 0;
        acc.symbol = "";
        bar.update(acc);
        barStart.update(windowStart);
        ctx.timerService().registerEventTimeTimer(windowStart + WINDOW_MS - 1);
    }

    @Override
    public void onTimer(long timestamp, OnTimerContext ctx, Collector<Kline> out) throws Exception {
        Long start = barStart.value();
        if (start == null || timestamp < start + WINDOW_MS - 1) {
            return; // 旧窗口遗留定时器
        }
        emit(ctx, start, out);
    }

    private void emit(Context ctx, long start, Collector<Kline> out) throws Exception {
        KlineAggregate.Acc acc = bar.value();
        if (acc == null || !acc.seen) {
            bar.clear();
            barStart.clear();
            return;
        }
        out.collect(Kline.newBuilder()
                .setMarket(Market.forNumber(acc.market))
                .setSymbol(acc.symbol)
                .setPeriodMin(KlineAggregate.PERIOD_MIN)
                .setBeginTsMs(start)
                .setOpen(acc.open)
                .setHigh(acc.high)
                .setLow(acc.low)
                .setClose(acc.close)
                .setVolume(acc.volume)
                .setAmount(acc.amount)
                .setTraceId(acc.traceId == null ? "" : acc.traceId)
                .build());
        lastClosedStart.update(start);
        bar.clear();
        barStart.clear();
        MDC.remove("trace_id");
    }
}
