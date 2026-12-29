package com.hqpush.rulecore.policy;

/**
 * 板块涨跌停幅度策略接口（Strategy 模式，参见 {@code docs/architecture/03-data-and-contracts.md}）。
 *
 * <p>默认策略 {@link #DEFAULT} 仅对 {@code A_SHARE} 生效：ST 标的 5%，科创板（688/689）与
 * 创业板（300/301）20%，北交所（43/83/92）30%，其余主板 10%，其余市场返回 0；
 * 价格比较统一采用 {@link #TICK_TOLERANCE}（0.01 元）最小报价容差。</p>
 */
@FunctionalInterface
public interface BoardLimitPolicy {

    /** 最小报价单位容差（元），避免低价股涨跌停取整后漏报。 */
    double TICK_TOLERANCE = 0.01;

    /** 未显式指定阈值时的默认提前预警裕度（%），如主板 10% -> 9.8%。 */
    double DEFAULT_LIMIT_MARGIN = 0.2;

    /** 默认 A 股板块涨跌停策略。 */
    BoardLimitPolicy DEFAULT = BoardLimitPolicy::defaultLimitPct;

    /**
     * 计算指定市场与标的的涨跌停幅度（%）；无涨跌停机制的市场返回 0。
     *
     * @param market 市场代码（空值默认 A_SHARE）
     * @param symbol 标的代码
     * @param st     是否 ST 标的
     * @return 板块涨跌停幅度（%）
     */
    double limitPct(String market, String symbol, boolean st);

    /** 解析生效阈值：显式阈值优先，否则回退 {@code limitPct - DEFAULT_LIMIT_MARGIN}。 */
    default double resolveThreshold(Double explicitThreshold, String market, String symbol, boolean st) {
        if (explicitThreshold != null) {
            return explicitThreshold;
        }
        double limit = limitPct(market, symbol, st);
        return limit > 0 ? limit - DEFAULT_LIMIT_MARGIN : 0.0;
    }

    /** 判定是否触及涨停（含 0.01 元最小报价单位容差）。 */
    default boolean isLimitUp(double last, double preClose, double thresholdPct) {
        return last + TICK_TOLERANCE >= preClose * (1.0 + thresholdPct / 100.0);
    }

    /** 判定是否触及跌停（含 0.01 元最小报价单位容差）。 */
    default boolean isLimitDown(double last, double preClose, double thresholdPct) {
        return last - TICK_TOLERANCE <= preClose * (1.0 - thresholdPct / 100.0);
    }

    /** 判断市场是否为 A 股（空值默认按 A_SHARE 处理）。 */
    static boolean isAShare(String market) {
        return market == null || market.isBlank()
                || "A_SHARE".equalsIgnoreCase(market.trim());
    }

    /** 默认板块涨跌停幅度实现：ST 5%，科创/创业 20%，北交所 30%，主板 10%，非 A 股 0%。 */
    static double defaultLimitPct(String market, String symbol, boolean st) {
        if (!isAShare(market)) {
            return 0.0;
        }
        if (st) {
            return 5.0;
        }
        if (symbol == null) {
            return 10.0;
        }
        String sym = symbol.trim();
        if (sym.startsWith("688") || sym.startsWith("689")
                || sym.startsWith("300") || sym.startsWith("301")) {
            return 20.0;
        }
        if (sym.startsWith("43") || sym.startsWith("83") || sym.startsWith("92")) {
            return 30.0;
        }
        return 10.0;
    }
}
