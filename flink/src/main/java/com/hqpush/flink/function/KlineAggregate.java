package com.hqpush.flink.function;

/**
 * 1m K 线窗口聚合常量与可变累加器（docs/04 §1 Kline）。
 *
 * 旧 {@code AggregateFunction} 实现会对累计量/额在窗口内求和导致成倍放大，已弃用并移除；
 * 实际聚合由 {@link KlineWindowFunction} 基于累计量差值状态机完成。
 * 5m/15m/60m/日K 由查询侧从 1m 滚动聚合（ClickHouse），深历史 5m 由 Baostock 回填直接落库。
 */
public final class KlineAggregate {

    public static final int PERIOD_MIN = 1;

    private KlineAggregate() {
    }

    /** 可变累加器：按事件时间维护窗口首末笔与极值。 */
    public static class Acc {
        public int market;
        public String symbol = "";
        public long beginTsMs;
        public long openTs;
        public long closeTs;
        public double open, high, low, close, volume, amount;
        public boolean seen;
        public String traceId = "";
    }
}
