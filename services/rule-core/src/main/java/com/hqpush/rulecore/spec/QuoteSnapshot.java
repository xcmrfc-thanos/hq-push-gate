package com.hqpush.rulecore.spec;

/**
 * 不可变行情快照。
 *
 * @param last       最新价
 * @param preClose   昨收价
 * @param high       当日最高价
 * @param low        当日最低价
 * @param volume     成交量
 * @param amount     成交额
 * @param tsMs       行情毫秒时间戳
 * @param hasHighLow 是否具备有效高低价；为 {@code false} 时振幅回退 {@code |last-preClose|/preClose*100}
 */
public record QuoteSnapshot(
        double last,
        double preClose,
        double high,
        double low,
        double volume,
        double amount,
        long tsMs,
        boolean hasHighLow) {

    /** 最新价是否为有限数值。 */
    public boolean hasValidPrice() {
        return Double.isFinite(last);
    }

    /** 最新价与昨收价是否均有效（昨收价大于 0）。 */
    public boolean hasValidPreClose() {
        return Double.isFinite(last) && Double.isFinite(preClose) && preClose > 0;
    }

    /** 相对昨收价的涨跌幅（%）；调用前需确保 {@link #hasValidPreClose()} 为 true。 */
    public double pctChange() {
        return (last - preClose) / preClose * 100.0;
    }

    /** 振幅（%）：有效高低价时取 {@code (high-low)/preClose*100}，否则回退 {@code |last-preClose|/preClose*100}。 */
    public double amplitude() {
        if (hasHighLow && Double.isFinite(high) && Double.isFinite(low)
                && high > 0 && low > 0 && high >= low) {
            return (high - low) / preClose * 100.0;
        }
        return Math.abs(last - preClose) / preClose * 100.0;
    }
}
