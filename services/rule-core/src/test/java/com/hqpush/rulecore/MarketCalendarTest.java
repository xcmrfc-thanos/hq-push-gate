package com.hqpush.rulecore;

import org.junit.jupiter.api.Test;

import java.lang.reflect.Method;
import java.time.Instant;
import java.time.ZoneId;
import java.time.ZonedDateTime;

import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * {@link MarketCalendar} 单元测试：覆盖 A_SHARE / HK / US / CRYPTO 开收盘、午休、周末与夏令时边界。
 */
class MarketCalendarTest {

    private static final ZoneId CST = ZoneId.of("Asia/Shanghai");
    private static final ZoneId HKT = ZoneId.of("Asia/Hong_Kong");
    private static final ZoneId NY = ZoneId.of("America/New_York");

    private static Instant weekday(ZoneId zone, int year, int month, int day, int hour, int min) {
        return ZonedDateTime.of(year, month, day, hour, min, 0, 0, zone).toInstant();
    }

    @Test
    void aShareOpenLunchCloseAndWeekendBoundaries() {
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", weekday(CST, 2026, 12, 15, 9, 24)));
        assertTrue(MarketCalendar.isTradingHours("A_SHARE", weekday(CST, 2026, 12, 15, 9, 25)));
        assertTrue(MarketCalendar.isTradingHours("A_SHARE", weekday(CST, 2026, 12, 15, 11, 35)));
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", weekday(CST, 2026, 12, 15, 11, 36)));
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", weekday(CST, 2026, 12, 15, 12, 30)));
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", weekday(CST, 2026, 12, 15, 12, 59)));
        assertTrue(MarketCalendar.isTradingHours("A_SHARE", weekday(CST, 2026, 12, 15, 13, 0)));
        assertTrue(MarketCalendar.isTradingHours("A_SHARE", weekday(CST, 2026, 12, 15, 15, 5)));
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", weekday(CST, 2026, 12, 15, 15, 6)));

        // 周六、周日休市
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", weekday(CST, 2026, 12, 19, 10, 30)));
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", weekday(CST, 2026, 12, 20, 14, 0)));
    }

    @Test
    void hkOpenLunchCloseAndWeekendBoundaries() {
        assertFalse(MarketCalendar.isTradingHours("HK", weekday(HKT, 2026, 12, 15, 9, 19)));
        assertTrue(MarketCalendar.isTradingHours("HK", weekday(HKT, 2026, 12, 15, 9, 20)));
        assertTrue(MarketCalendar.isTradingHours("HK", weekday(HKT, 2026, 12, 15, 12, 0)));
        assertFalse(MarketCalendar.isTradingHours("HK", weekday(HKT, 2026, 12, 15, 12, 1)));
        assertFalse(MarketCalendar.isTradingHours("HK", weekday(HKT, 2026, 12, 15, 12, 30)));
        assertTrue(MarketCalendar.isTradingHours("HK", weekday(HKT, 2026, 12, 15, 13, 0)));
        assertTrue(MarketCalendar.isTradingHours("HK", weekday(HKT, 2026, 12, 15, 16, 5)));
        assertFalse(MarketCalendar.isTradingHours("HK", weekday(HKT, 2026, 12, 15, 16, 6)));
        assertFalse(MarketCalendar.isTradingHours("HK", weekday(HKT, 2026, 12, 19, 10, 30)));
    }

    @Test
    void usStandardAndDaylightSavingTimeAndWeekend() {
        // 冬令时 EST (UTC-5)：2026-12-15 09:30 EST == 14:30 UTC
        assertFalse(MarketCalendar.isTradingHours("US", Instant.parse("2026-12-15T14:29:00Z")));
        assertTrue(MarketCalendar.isTradingHours("US", Instant.parse("2026-12-15T14:30:00Z")));
        assertTrue(MarketCalendar.isTradingHours("US", Instant.parse("2026-12-15T21:00:00Z")));
        assertFalse(MarketCalendar.isTradingHours("US", Instant.parse("2026-12-15T21:01:00Z")));

        // 夏令时 EDT (UTC-4)：2026-07-15 09:30 EDT == 13:30 UTC
        assertFalse(MarketCalendar.isTradingHours("US", Instant.parse("2026-07-15T13:29:00Z")));
        assertTrue(MarketCalendar.isTradingHours("US", Instant.parse("2026-07-15T13:30:00Z")));
        assertTrue(MarketCalendar.isTradingHours("US", Instant.parse("2026-07-15T20:00:00Z")));
        assertFalse(MarketCalendar.isTradingHours("US", Instant.parse("2026-07-15T20:01:00Z")));

        // 周末休市
        assertFalse(MarketCalendar.isTradingHours("US", weekday(NY, 2026, 12, 19, 11, 0)));
    }

    @Test
    void cryptoAlwaysOpen() {
        assertTrue(MarketCalendar.isTradingHours("CRYPTO", Instant.parse("2026-12-19T03:00:00Z")));
        assertTrue(MarketCalendar.isTradingHours("CRYPTO", Instant.parse("2026-12-20T23:59:59Z")));
        assertTrue(MarketCalendar.withinTradingSession("CRYPTO", "open", Instant.parse("2026-12-19T03:00:00Z")));
        assertTrue(MarketCalendar.withinTradingSession("CRYPTO", "close", Instant.parse("2026-12-20T03:00:00Z")));
    }

    @Test
    void withinTradingSessionOpenCloseAndAll() {
        Instant aMorning = weekday(CST, 2026, 12, 15, 10, 0);
        Instant aLunch = weekday(CST, 2026, 12, 15, 12, 15);
        Instant aAfternoon = weekday(CST, 2026, 12, 15, 14, 0);
        Instant saturday = Instant.parse("2026-12-19T02:00:00Z");

        assertTrue(MarketCalendar.withinTradingSession("A_SHARE", "open", aMorning));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "close", aMorning));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "open", aLunch));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "close", aLunch));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "open", aAfternoon));
        assertTrue(MarketCalendar.withinTradingSession("A_SHARE", "close", aAfternoon));

        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "open", saturday));
        assertTrue(MarketCalendar.withinTradingSession("A_SHARE", "all", saturday));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "invalid", aMorning));

        Instant hkClose = weekday(HKT, 2026, 12, 15, 15, 30);
        assertTrue(MarketCalendar.withinTradingSession("HK", "close", hkClose));
        assertFalse(MarketCalendar.withinTradingSession("HK", "open", hkClose));

        Instant usMid = weekday(NY, 2026, 12, 15, 12, 0);
        assertTrue(MarketCalendar.withinTradingSession("US", "open", usMid));
        assertTrue(MarketCalendar.withinTradingSession("US", "close", usMid));
    }

    @Test
    void openMarketSqlAndNoLegacyChinaAlias() {
        String sql = MarketCalendar.OPEN_MARKET_SQL;
        assertTrue(sql.contains("market = 'CRYPTO'"), sql);
        assertTrue(sql.contains("market = 'A_SHARE'") && sql.contains("Asia/Shanghai"), sql);
        assertTrue(sql.contains("market = 'HK'") && sql.contains("Asia/Hong_Kong"), sql);
        assertTrue(sql.contains("market = 'US'") && sql.contains("America/New_York"), sql);

        for (Method m : MarketCalendar.class.getDeclaredMethods()) {
            assertFalse("isChinaTradingHours".equals(m.getName()),
                    "legacy isChinaTradingHours alias must not exist");
        }
    }
}
