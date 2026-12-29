package com.hqpush.flink.function;

import com.hqpush.contract.hqv1.Kline;
import com.hqpush.contract.hqv1.Market;
import com.hqpush.contract.hqv1.Tick;
import org.apache.flink.api.common.functions.OpenContext;
import org.apache.flink.api.common.state.MapState;
import org.apache.flink.api.common.state.MapStateDescriptor;
import org.apache.flink.api.common.state.StateTtlConfig;
import org.apache.flink.api.common.state.ValueState;
import org.apache.flink.api.common.state.ValueStateDescriptor;
import org.apache.flink.metrics.Counter;
import org.apache.flink.streaming.api.functions.KeyedProcessFunction;
import org.apache.flink.util.Collector;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.slf4j.MDC;

import java.time.Duration;
import java.time.Instant;
import java.time.ZoneId;

/**
 * 1m K 线事件时间聚合算子（{@code Tick.volume/amount} 为当日累计值，参见
 * {@code docs/architecture/03-data-and-contracts.md}）。
 *
 * <p>状态机不变量：</p>
 * <ul>
 *   <li>严格按 Watermark 闭窗：每个活跃分钟桶存入 {@code windowsState}，仅在
 *       {@code onTimer} 中按事件时间顺序发射并移除，绝不提前截断上一分钟；</li>
 *   <li>累计量/额差值在 {@code onTimer} 闭窗阶段计算，确保跨分钟乱序 Tick 的成交量正确归属
 *       对应分钟桶，不发生跨桶错配或同日回落暴增；</li>
 *   <li>迟到数据（watermark 已越过桶末尾）安全丢弃并递增 {@code klineLateDropped} 指标；</li>
 *   <li>累计基线合并为单个纯 POJO {@link KlineBaselineState}（{@code PojoSerializer} 零 Kryo 回退），
 *       配置 30 天 RocksDB TTL，默认开启冷启动首笔基线（{@code baselineOnFirstTick=true}）。</li>
 * </ul>
 */
public class KlineWindowFunction extends KeyedProcessFunction<String, Tick, Kline> {

    private static final long serialVersionUID = 1L;
    public static final long WINDOW_MS = 60_000L;
    public static final String BASELINE_STATE_NAME = "kline-baseline";

    private static final Logger LOG = LoggerFactory.getLogger(KlineWindowFunction.class);
    private static final ZoneId CST = ZoneId.of("Asia/Shanghai");
    private static final ZoneId HKT = ZoneId.of("Asia/Hong_Kong");
    private static final ZoneId NY = ZoneId.of("America/New_York");
    private static final ZoneId UTC = ZoneId.of("UTC");

    private static final StateTtlConfig CUMULATIVE_STATE_TTL = StateTtlConfig
            .newBuilder(Duration.ofDays(30))
            .setUpdateType(StateTtlConfig.UpdateType.OnCreateAndWrite)
            .setStateVisibility(StateTtlConfig.StateVisibility.NeverReturnExpired)
            .cleanupInRocksdbCompactFilter(1000)
            .build();

    /** 累计成交量/额基线纯 POJO（原生 {@code PojoSerializer} 序列化，无 {@code LocalDate} Kryo 回退）。 */
    public static class KlineBaselineState {
        public long lastTradingEpochDay;
        public long lastCumTs;
        public double lastCumVol;
        public double lastCumAmt;

        public KlineBaselineState() {
        }

        public KlineBaselineState(long lastTradingEpochDay, long lastCumTs,
                                  double lastCumVol, double lastCumAmt) {
            this.lastTradingEpochDay = lastTradingEpochDay;
            this.lastCumTs = lastCumTs;
            this.lastCumVol = lastCumVol;
            this.lastCumAmt = lastCumAmt;
        }
    }

    /** 冷启动首笔是否当作累计基线（默认 true，防盘中重启将历史累计量灌入首根 K 线）。 */
    private final boolean baselineOnFirstTick;

    private transient MapState<Long, KlineAggregate.Acc> windowsState;
    private transient ValueState<KlineBaselineState> baselineState;
    private transient Counter lateDroppedCounter;

    public KlineWindowFunction() {
        this(true);
    }

    public KlineWindowFunction(boolean baselineOnFirstTick) {
        this.baselineOnFirstTick = baselineOnFirstTick;
    }

    @Override
    public void open(OpenContext openContext) {
        windowsState = getRuntimeContext().getMapState(
                new MapStateDescriptor<>("kline-windows", Long.class, KlineAggregate.Acc.class));
        ValueStateDescriptor<KlineBaselineState> baselineDesc =
                new ValueStateDescriptor<>(BASELINE_STATE_NAME, KlineBaselineState.class);
        baselineDesc.enableTimeToLive(CUMULATIVE_STATE_TTL);
        baselineState = getRuntimeContext().getState(baselineDesc);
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

            if (ctx.timerService().currentWatermark() > windowEnd) {
                lateDroppedCounter.inc();
                LOG.debug("drop late tick symbol={} ts={} windowStart={} wm={}",
                        tick.getSymbol(), ts, windowStart, ctx.timerService().currentWatermark());
                return;
            }

            double price = tick.getLastPrice();
            double vol = tick.getVolume();
            double amt = tick.getAmount();
            KlineAggregate.Acc acc = windowsState.get(windowStart);
            if (acc == null) {
                acc = new KlineAggregate.Acc();
                acc.seen = true;
                acc.market = tick.getMarketValue();
                acc.symbol = tick.getSymbol();
                acc.beginTsMs = windowStart;
                acc.openTs = ts;
                acc.closeTs = ts;
                acc.open = price;
                acc.high = price;
                acc.low = price;
                acc.close = price;
                acc.minCumVol = vol;
                acc.maxCumVol = vol;
                acc.minCumAmt = amt;
                acc.maxCumAmt = amt;
                acc.traceId = traceId == null ? "" : traceId;
                ctx.timerService().registerEventTimeTimer(windowEnd);
            } else {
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
                acc.minCumVol = Math.min(acc.minCumVol, vol);
                acc.maxCumVol = Math.max(acc.maxCumVol, vol);
                acc.minCumAmt = Math.min(acc.minCumAmt, amt);
                acc.maxCumAmt = Math.max(acc.maxCumAmt, amt);
            }
            windowsState.put(windowStart, acc);
        } finally {
            MDC.remove("trace_id");
        }
    }

    /**
     * 在闭窗阶段（按事件时间顺序）计算当前分钟桶的成交量与成交额增量。
     */
    private double[] cumulativeDelta(KlineAggregate.Acc acc) throws Exception {
        long curEpochDay = toTradingEpochDay(acc.market, acc.closeTs);
        KlineBaselineState base = baselineState.value();

        double deltaV;
        double deltaA;
        if (base == null) {
            if (baselineOnFirstTick) {
                deltaV = Math.max(0.0, acc.maxCumVol - acc.minCumVol);
                deltaA = Math.max(0.0, acc.maxCumAmt - acc.minCumAmt);
            } else {
                deltaV = Math.max(0.0, acc.maxCumVol);
                deltaA = Math.max(0.0, acc.maxCumAmt);
            }
            baselineState.update(new KlineBaselineState(curEpochDay, acc.closeTs, acc.maxCumVol, acc.maxCumAmt));
        } else if (curEpochDay > base.lastTradingEpochDay) {
            deltaV = Math.max(0.0, acc.maxCumVol);
            deltaA = Math.max(0.0, acc.maxCumAmt);
            base.lastTradingEpochDay = curEpochDay;
            base.lastCumTs = acc.closeTs;
            base.lastCumVol = acc.maxCumVol;
            base.lastCumAmt = acc.maxCumAmt;
            baselineState.update(base);
        } else if (curEpochDay == base.lastTradingEpochDay
                && acc.closeTs >= base.lastCumTs
                && acc.maxCumVol >= base.lastCumVol) {
            deltaV = acc.maxCumVol - base.lastCumVol;
            deltaA = Math.max(0.0, acc.maxCumAmt - base.lastCumAmt);
            base.lastCumTs = acc.closeTs;
            base.lastCumVol = acc.maxCumVol;
            base.lastCumAmt = acc.maxCumAmt;
            baselineState.update(base);
        } else {
            deltaV = 0.0;
            deltaA = 0.0;
        }
        return new double[]{deltaV, deltaA};
    }

    private static long toTradingEpochDay(int market, long ts) {
        Market m = Market.forNumber(market);
        ZoneId zone;
        if (m == Market.HK) {
            zone = HKT;
        } else if (m == Market.US) {
            zone = NY;
        } else if (m == Market.CRYPTO) {
            zone = UTC;
        } else {
            zone = CST;
        }
        return Instant.ofEpochMilli(ts).atZone(zone).toLocalDate().toEpochDay();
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
        double[] delta = cumulativeDelta(acc);
        out.collect(Kline.newBuilder()
                .setMarketValue(acc.market)
                .setSymbol(acc.symbol)
                .setPeriodMin(KlineAggregate.PERIOD_MIN)
                .setBeginTsMs(windowStart)
                .setOpen(acc.open)
                .setHigh(acc.high)
                .setLow(acc.low)
                .setClose(acc.close)
                .setVolume(delta[0])
                .setAmount(delta[1])
                .setTraceId(acc.traceId == null ? "" : acc.traceId)
                .build());
    }
}
