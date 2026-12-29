package com.hqpush.flink.function;

import java.util.Arrays;

/**
 * 脉冲规则有界滑动时间窗状态（Flink POJO，走原生 {@code PojoSerializer} 零 Kryo 回退）。
 *
 * <p>以按事件时间升序排列的环形数组维护窗口内 {@code (timestampMs, price)} 样本，支持按
 * {@code windowSec} 精确驱逐过期样本、计算窗口内精确 {@code min/max} 基准价以杜绝跨窗边界漏报，
 * 并通过 {@link #MAX_SAMPLES} 严格限制单规则状态内存上限。</p>
 */
public class SpikeSlidingWindow {

    /** 单规则滑动窗口最大样本数上限（防高频行情突发导致状态无限膨胀）。 */
    public static final int MAX_SAMPLES = 512;
    private static final int INITIAL_CAPACITY = 16;
    private static final int SHRINK_THRESHOLD = 64;

    public long[] timestamps;
    public double[] prices;
    public int head;
    public int size;

    public SpikeSlidingWindow() {
        this.timestamps = new long[0];
        this.prices = new double[0];
        this.head = 0;
        this.size = 0;
    }

    public boolean isEmpty() {
        return size == 0;
    }

    public int size() {
        return size;
    }

    public long oldestTimestamp() {
        if (size == 0) {
            return Long.MIN_VALUE;
        }
        return timestamps[head];
    }

    public long latestTimestamp() {
        if (size == 0) {
            return Long.MIN_VALUE;
        }
        return timestamps[slot(size - 1)];
    }

    /** 驱逐所有严格早于 {@code minTsInclusive} 的过期样本。 */
    public void evictOlderThan(long minTsInclusive) {
        if (size == 0) {
            return;
        }
        int cap = timestamps.length;
        while (size > 0 && timestamps[head] < minTsInclusive) {
            head = (head + 1) % cap;
            size--;
        }
        if (size == 0) {
            head = 0;
        }
    }

    /**
     * 按方向从当前滑动窗口内全部有效样本中选取精确基准价（{@code up} 取窗口最低价，
     * {@code down} 取窗口最高价，{@code both} 取相对 {@code lastPrice} 波动幅度更大的一侧极值）。
     */
    public double selectBaseline(String direction, double lastPrice) {
        return selectBaselineSince(direction, lastPrice, Long.MIN_VALUE);
    }

    /**
     * 仅在事件时间 {@code >= minTsInclusive} 的子窗口内选取精确基准价（供单标的共享滑动窗服务多窗口长度规则）。
     */
    public double selectBaselineSince(String direction, double lastPrice, long minTsInclusive) {
        if (size == 0 || !Double.isFinite(lastPrice) || lastPrice <= 0.0) {
            return Double.NaN;
        }
        double minPrice = Double.POSITIVE_INFINITY;
        double maxPrice = Double.NEGATIVE_INFINITY;
        boolean found = false;
        for (int i = size - 1; i >= 0; i--) {
            int idx = slot(i);
            if (timestamps[idx] < minTsInclusive) {
                break;
            }
            double p = prices[idx];
            if (p < minPrice) {
                minPrice = p;
            }
            if (p > maxPrice) {
                maxPrice = p;
            }
            found = true;
        }
        if (!found || !Double.isFinite(minPrice) || minPrice <= 0.0 || !Double.isFinite(maxPrice) || maxPrice <= 0.0) {
            return Double.NaN;
        }
        if ("up".equals(direction)) {
            return minPrice;
        }
        if ("down".equals(direction)) {
            return maxPrice;
        }
        double upPct = (lastPrice - minPrice) / minPrice * 100.0;
        double downPct = (lastPrice - maxPrice) / maxPrice * 100.0;
        return Math.abs(upPct) >= Math.abs(downPct) ? minPrice : maxPrice;
    }

    /** 追加样本并维护事件时间升序与默认内存上限 {@link #MAX_SAMPLES}。 */
    public void add(long ts, double price) {
        add(ts, price, MAX_SAMPLES);
    }

    /** 追加样本并维护事件时间升序与显式内存上限 {@code maxSamples}。 */
    public void add(long ts, double price, int maxSamples) {
        if (!Double.isFinite(price) || price <= 0.0 || maxSamples <= 0) {
            return;
        }
        if (size == 0 || ts >= latestTimestamp()) {
            appendInOrder(ts, price, maxSamples);
            return;
        }
        insertOutOfOrder(ts, price, maxSamples);
    }

    /** 脉冲命中后将滑动窗重置为当前触发样本，避免无冷却场景下平盘 Tick 重复触发，同时保留反向/二次突变感知。 */
    public void resetTo(long ts, double price) {
        if (!Double.isFinite(price) || price <= 0.0) {
            head = 0;
            size = 0;
            return;
        }
        if (timestamps.length == 0 || timestamps.length > SHRINK_THRESHOLD) {
            timestamps = new long[INITIAL_CAPACITY];
            prices = new double[INITIAL_CAPACITY];
        }
        timestamps[0] = ts;
        prices[0] = price;
        head = 0;
        size = 1;
    }

    private void appendInOrder(long ts, double price, int maxSamples) {
        ensureCapacityForOneMore(maxSamples);
        int cap = timestamps.length;
        if (size == cap) {
            head = (head + 1) % cap;
            size--;
        }
        int tail = slot(size);
        timestamps[tail] = ts;
        prices[tail] = price;
        size++;
    }

    private void insertOutOfOrder(long ts, double price, int maxSamples) {
        if (size >= maxSamples && ts <= oldestTimestamp()) {
            return;
        }
        linearize(Math.min(maxSamples, Math.max(INITIAL_CAPACITY,
                size < timestamps.length ? timestamps.length : Math.min(maxSamples, timestamps.length * 2))));
        if (size == maxSamples) {
            System.arraycopy(timestamps, 1, timestamps, 0, size - 1);
            System.arraycopy(prices, 1, prices, 0, size - 1);
            size--;
        }
        int pos = size;
        while (pos > 0 && timestamps[pos - 1] > ts) {
            timestamps[pos] = timestamps[pos - 1];
            prices[pos] = prices[pos - 1];
            pos--;
        }
        timestamps[pos] = ts;
        prices[pos] = price;
        size++;
    }

    private void ensureCapacityForOneMore(int maxSamples) {
        if (timestamps.length == 0) {
            int init = Math.min(INITIAL_CAPACITY, maxSamples);
            timestamps = new long[init];
            prices = new double[init];
            head = 0;
            return;
        }
        if (size == timestamps.length && timestamps.length < maxSamples) {
            int nextCap = Math.min(maxSamples, Math.max(INITIAL_CAPACITY, timestamps.length * 2));
            linearize(nextCap);
        }
    }

    private void linearize(int targetCap) {
        int cap = Math.max(targetCap, Math.max(size, 1));
        if (head == 0 && timestamps.length == cap) {
            return;
        }
        long[] nextTs = new long[cap];
        double[] nextPrices = new double[cap];
        for (int i = 0; i < size; i++) {
            int idx = slot(i);
            nextTs[i] = timestamps[idx];
            nextPrices[i] = prices[idx];
        }
        timestamps = nextTs;
        prices = nextPrices;
        head = 0;
    }

    private int slot(int offset) {
        return (head + offset) % timestamps.length;
    }

    @Override
    public String toString() {
        return "SpikeSlidingWindow{size=" + size + ", head=" + head + ", cap=" + timestamps.length
                + ", ts=" + Arrays.toString(Arrays.copyOf(timestamps, Math.min(size, 4))) + '}';
    }
}
