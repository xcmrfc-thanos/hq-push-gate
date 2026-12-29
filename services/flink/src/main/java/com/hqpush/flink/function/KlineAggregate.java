package com.hqpush.flink.function;

/**
 * 1m K 线窗口聚合常量与可变累加器（参见 {@code docs/architecture/03-data-and-contracts.md}）。
 *
 * <p>实际聚合由 {@link KlineWindowFunction} 在事件时间 Watermark 闭窗阶段按累计量差值完成，
 * 5m/15m/60m/日 K 由查询侧从 1m 滚动聚合（ClickHouse），深历史 5m 由离线回填直接落库。</p>
 */
public final class KlineAggregate {

    public static final int PERIOD_MIN = 1;

    private KlineAggregate() {
    }

    /** 可变累加器：按事件时间维护窗口首末笔价格、极值以及窗内累计量/额上下界。 */
    public static class Acc {
        public int market;
        public String symbol = "";
        public long beginTsMs;
        public long openTs;
        public long closeTs;
        public double open;
        public double high;
        public double low;
        public double close;
        public double minCumVol;
        public double maxCumVol;
        public double minCumAmt;
        public double maxCumAmt;
        public boolean seen;
        public String traceId = "";
    }
}
