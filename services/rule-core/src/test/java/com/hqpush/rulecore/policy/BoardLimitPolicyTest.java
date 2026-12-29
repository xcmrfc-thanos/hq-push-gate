package com.hqpush.rulecore.policy;

import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * {@link BoardLimitPolicy} 单元测试：验证各板块涨跌停幅度、ST 5%、0.01 元容差与自定义策略注入。
 */
class BoardLimitPolicyTest {

    @Test
    void defaultBoardLimitMappingAndMarkets() {
        BoardLimitPolicy p = BoardLimitPolicy.DEFAULT;
        assertEquals(5.0, p.limitPct("A_SHARE", "600000", true));
        assertEquals(10.0, p.limitPct("A_SHARE", "600519", false));
        assertEquals(20.0, p.limitPct("A_SHARE", "300750", false));
        assertEquals(20.0, p.limitPct("A_SHARE", "688981", false));
        assertEquals(30.0, p.limitPct("A_SHARE", "830799", false));
        assertEquals(30.0, p.limitPct("A_SHARE", "920001", false));
        assertEquals(0.0, p.limitPct("HK", "00700", false));
        assertEquals(0.0, p.limitPct("US", "AAPL", false));
        assertEquals(0.0, p.limitPct("CRYPTO", "BTC-USDT", false));
    }

    @Test
    void thresholdResolutionAndTickTolerance() {
        BoardLimitPolicy p = BoardLimitPolicy.DEFAULT;
        assertEquals(9.8, p.resolveThreshold(null, "A_SHARE", "600519", false), 1e-6);
        assertEquals(4.8, p.resolveThreshold(null, "A_SHARE", "600000", true), 1e-6);
        assertEquals(19.8, p.resolveThreshold(null, "A_SHARE", "300750", false), 1e-6);
        assertEquals(9.5, p.resolveThreshold(9.5, "A_SHARE", "600519", false), 1e-6);

        // 1.94 * 1.10 = 2.134 -> 涨停价 2.13；1.94 * 0.90 = 1.746 -> 跌停价 1.75
        assertTrue(p.isLimitUp(2.13, 1.94, 9.8));
        assertFalse(p.isLimitUp(2.10, 1.94, 9.8));
        assertTrue(p.isLimitDown(1.75, 1.94, 9.8));
        assertFalse(p.isLimitDown(1.78, 1.94, 9.8));
    }

    @Test
    void customStrategyCanOverrideLimits() {
        BoardLimitPolicy flat15 = (market, symbol, st) -> "A_SHARE".equals(market) ? 15.0 : 0.0;
        assertEquals(15.0, flat15.limitPct("A_SHARE", "600000", false));
        assertEquals(14.8, flat15.resolveThreshold(null, "A_SHARE", "600000", false), 1e-6);
    }
}
