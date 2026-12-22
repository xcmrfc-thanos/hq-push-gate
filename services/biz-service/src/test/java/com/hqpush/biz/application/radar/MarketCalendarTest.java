package com.hqpush.biz.application.radar;

import org.apache.ibatis.annotations.Select;
import org.junit.jupiter.api.Test;

import java.time.ZoneId;
import java.time.ZonedDateTime;

import static org.junit.jupiter.api.Assertions.*;

class MarketCalendarTest {

    @Test
    void multiMarketTradingHoursUseLocalExchangeTime() {
        ZoneId sh = ZoneId.of("Asia/Shanghai");
        ZoneId ny = ZoneId.of("America/New_York");
        ZonedDateTime t = ZonedDateTime.of(2026, 12, 15, 10, 30, 0, 0, sh);
        assertTrue(MarketCalendar.isTradingHours("A_SHARE", t));
        assertTrue(MarketCalendar.isTradingHours("HK", t));
        assertFalse(MarketCalendar.isTradingHours("US", t));
        assertTrue(MarketCalendar.isTradingHours("US", ZonedDateTime.of(2026, 12, 15, 10, 30, 0, 0, ny)));
        assertTrue(MarketCalendar.isTradingHours("CRYPTO", ZonedDateTime.of(2026, 12, 19, 3, 0, 0, 0, sh)));
    }

    @Test
    void chinaLunchBreakAndWeekendClosed() {
        ZoneId sh = ZoneId.of("Asia/Shanghai");
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", ZonedDateTime.of(2026, 12, 15, 12, 0, 0, 0, sh)));
        assertTrue(MarketCalendar.isChinaTradingHours(ZonedDateTime.of(2026, 12, 15, 13, 30, 0, 0, sh)));
        assertFalse(MarketCalendar.isChinaTradingHours(ZonedDateTime.of(2026, 12, 19, 10, 30, 0, 0, sh)));
    }

    @Test
    void openMarketSqlCoversAllMarketsAndTimeZones() {
        String sql = MarketCalendar.OPEN_MARKET_SQL;
        assertTrue(sql.contains("trading_hours_only = 0 OR market = 'CRYPTO'"), sql);
        assertTrue(sql.contains("market = 'A_SHARE'") && sql.contains("Asia/Shanghai"), sql);
        assertTrue(sql.contains("market = 'HK'") && sql.contains("Asia/Hong_Kong"), sql);
        assertTrue(sql.contains("market = 'US'") && sql.contains("America/New_York"), sql);
    }

    @Test
    void mapperDueQueryReusesMarketCalendarSql() throws Exception {
        Select sel = Class.forName("com.hqpush.biz.domain.StrategyRadarMapper")
                .getMethod("listDueActive", int.class).getAnnotation(Select.class);
        String sql = String.join(" ", sel.value());
        assertTrue(sql.contains(MarketCalendar.OPEN_MARKET_SQL), sql);
        assertTrue(sql.contains("ORDER BY last_run_at ASC NULLS FIRST, id ASC LIMIT #{limit}"), sql);
    }
}
