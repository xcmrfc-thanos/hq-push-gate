package com.hqpush.rulecore.calendar;

import org.junit.jupiter.api.Test;

import java.lang.reflect.Method;
import java.time.Instant;
import java.time.ZoneId;
import java.time.ZonedDateTime;

import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * {@link MarketCalendar} 单元测试：覆盖 A_SHARE / HK / US / CRYPTO 开收盘、午休、周末、DST 与 BOOLEAN SQL。
 */
class MarketCalendarTest {

    private static final ZoneId CST = ZoneId.of("Asia/Shanghai");
    private static final ZoneId HKT = ZoneId.of("Asia/Hong_Kong");
    private static final ZoneId NY = ZoneId.of("America/New_York");

    private static Instant at(ZoneId zone, int year, int month, int day, int hour, int min) {
        return ZonedDateTime.of(year, month, day, hour, min, 0, 0, zone).toInstant();
    }

    @Test
    void aShareOpenLunchCloseAndWeekendBoundaries() {
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", at(CST, 2026, 12, 15, 9, 24)));
        assertTrue(MarketCalendar.isTradingHours("A_SHARE", at(CST, 2026, 12, 15, 9, 25)));
        assertTrue(MarketCalendar.isTradingHours("A_SHARE", at(CST, 2026, 12, 15, 11, 35)));
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", at(CST, 2026, 12, 15, 11, 36)));
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", at(CST, 2026, 12, 15, 12, 30)));
        assertTrue(MarketCalendar.isTradingHours("A_SHARE", at(CST, 2026, 12, 15, 13, 0)));
        assertTrue(MarketCalendar.isTradingHours("A_SHARE", at(CST, 2026, 12, 15, 15, 5)));
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", at(CST, 2026, 12, 15, 15, 6)));
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", at(CST, 2026, 12, 19, 10, 30)));
        assertFalse(MarketCalendar.isTradingHours("A_SHARE", at(CST, 2026, 12, 20, 14, 0)));
    }

    @Test
    void hkOpenLunchCloseAndWeekendBoundaries() {
        assertFalse(MarketCalendar.isTradingHours("HK", at(HKT, 2026, 12, 15, 9, 19)));
        assertTrue(MarketCalendar.isTradingHours("HK", at(HKT, 2026, 12, 15, 9, 20)));
        assertTrue(MarketCalendar.isTradingHours("HK", at(HKT, 2026, 12, 15, 12, 0)));
        assertFalse(MarketCalendar.isTradingHours("HK", at(HKT, 2026, 12, 15, 12, 1)));
        assertTrue(MarketCalendar.isTradingHours("HK", at(HKT, 2026, 12, 15, 13, 0)));
        assertTrue(MarketCalendar.isTradingHours("HK", at(HKT, 2026, 12, 15, 16, 5)));
        assertFalse(MarketCalendar.isTradingHours("HK", at(HKT, 2026, 12, 15, 16, 6)));
        assertFalse(MarketCalendar.isTradingHours("HK", at(HKT, 2026, 12, 19, 10, 30)));
    }

    @Test
    void usStandardAndDaylightSavingTimeAndWeekend() {
        assertFalse(MarketCalendar.isTradingHours("US", Instant.parse("2026-12-15T14:29:00Z")));
        assertTrue(MarketCalendar.isTradingHours("US", Instant.parse("2026-12-15T14:30:00Z")));
        assertTrue(MarketCalendar.isTradingHours("US", Instant.parse("2026-12-15T21:00:00Z")));
        assertFalse(MarketCalendar.isTradingHours("US", Instant.parse("2026-12-15T21:01:00Z")));

        assertFalse(MarketCalendar.isTradingHours("US", Instant.parse("2026-07-15T13:29:00Z")));
        assertTrue(MarketCalendar.isTradingHours("US", Instant.parse("2026-07-15T13:30:00Z")));
        assertTrue(MarketCalendar.isTradingHours("US", Instant.parse("2026-07-15T20:00:00Z")));
        assertFalse(MarketCalendar.isTradingHours("US", Instant.parse("2026-07-15T20:01:00Z")));

        assertFalse(MarketCalendar.isTradingHours("US", at(NY, 2026, 12, 19, 11, 0)));
    }

    @Test
    void cryptoAndWithinTradingSession() {
        Instant saturday = Instant.parse("2026-12-19T03:00:00Z");
        assertTrue(MarketCalendar.isTradingHours("CRYPTO", saturday));
        assertTrue(MarketCalendar.withinTradingSession("CRYPTO", "open", saturday));

        Instant aMorning = at(CST, 2026, 12, 15, 10, 0);
        Instant aLunch = at(CST, 2026, 12, 15, 12, 15);
        Instant aAfternoon = at(CST, 2026, 12, 15, 14, 0);
        assertTrue(MarketCalendar.withinTradingSession("A_SHARE", "open", aMorning));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "close", aMorning));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "open", aLunch));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "close", aLunch));
        assertTrue(MarketCalendar.withinTradingSession("A_SHARE", "close", aAfternoon));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "open", saturday));
        assertTrue(MarketCalendar.withinTradingSession("A_SHARE", "all", saturday));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "unknown", aMorning));

        Instant hkClose = at(HKT, 2026, 12, 15, 15, 30);
        assertTrue(MarketCalendar.withinTradingSession("HK", "close", hkClose));
        assertFalse(MarketCalendar.withinTradingSession("HK", "open", hkClose));
    }

    @Test
    void withinTradingSessionFastPathsAndEpochMsBoundaries() {
        long saturdayMs = Instant.parse("2026-12-19T03:00:00Z").toEpochMilli();
        Instant saturday = Instant.ofEpochMilli(saturdayMs);

        for (String market : new String[] {"A_SHARE", "HK", "US", "CRYPTO", null, " "}) {
            for (String session : new String[] {"all", "ALL", "All", null, "", "   ", " all "}) {
                assertTrue(MarketCalendar.withinTradingSession(market, session, saturdayMs));
                assertTrue(MarketCalendar.withinTradingSession(market, session, saturday));
            }
        }

        // A_SHARE open / close boundaries via epochMs
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "open", at(CST, 2026, 12, 15, 9, 24).toEpochMilli()));
        assertTrue(MarketCalendar.withinTradingSession("A_SHARE", "open", at(CST, 2026, 12, 15, 9, 25).toEpochMilli()));
        assertTrue(MarketCalendar.withinTradingSession("A_SHARE", "open", at(CST, 2026, 12, 15, 11, 35).toEpochMilli()));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "open", at(CST, 2026, 12, 15, 11, 36).toEpochMilli()));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "close", at(CST, 2026, 12, 15, 12, 59).toEpochMilli()));
        assertTrue(MarketCalendar.withinTradingSession("A_SHARE", "close", at(CST, 2026, 12, 15, 13, 0).toEpochMilli()));
        assertTrue(MarketCalendar.withinTradingSession("A_SHARE", "close", at(CST, 2026, 12, 15, 15, 5).toEpochMilli()));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "close", at(CST, 2026, 12, 15, 15, 6).toEpochMilli()));

        // HK open / close boundaries via epochMs
        assertFalse(MarketCalendar.withinTradingSession("HK", "open", at(HKT, 2026, 12, 15, 9, 19).toEpochMilli()));
        assertTrue(MarketCalendar.withinTradingSession("HK", "open", at(HKT, 2026, 12, 15, 9, 20).toEpochMilli()));
        assertTrue(MarketCalendar.withinTradingSession("HK", "open", at(HKT, 2026, 12, 15, 12, 0).toEpochMilli()));
        assertFalse(MarketCalendar.withinTradingSession("HK", "open", at(HKT, 2026, 12, 15, 12, 1).toEpochMilli()));
        assertFalse(MarketCalendar.withinTradingSession("HK", "close", at(HKT, 2026, 12, 15, 12, 59).toEpochMilli()));
        assertTrue(MarketCalendar.withinTradingSession("HK", "close", at(HKT, 2026, 12, 15, 13, 0).toEpochMilli()));
        assertTrue(MarketCalendar.withinTradingSession("HK", "close", at(HKT, 2026, 12, 15, 16, 5).toEpochMilli()));
        assertFalse(MarketCalendar.withinTradingSession("HK", "close", at(HKT, 2026, 12, 15, 16, 6).toEpochMilli()));

        // US open / close boundaries (EST) and DST (EDT) via epochMs
        assertFalse(MarketCalendar.withinTradingSession("US", "open", Instant.parse("2026-12-15T14:29:00Z").toEpochMilli()));
        assertTrue(MarketCalendar.withinTradingSession("US", "open", Instant.parse("2026-12-15T14:30:00Z").toEpochMilli()));
        assertTrue(MarketCalendar.withinTradingSession("US", "close", Instant.parse("2026-12-15T21:00:00Z").toEpochMilli()));
        assertFalse(MarketCalendar.withinTradingSession("US", "close", Instant.parse("2026-12-15T21:01:00Z").toEpochMilli()));
        assertFalse(MarketCalendar.withinTradingSession("US", "open", Instant.parse("2026-07-15T13:29:00Z").toEpochMilli()));
        assertTrue(MarketCalendar.withinTradingSession("US", "open", Instant.parse("2026-07-15T13:30:00Z").toEpochMilli()));
        assertTrue(MarketCalendar.withinTradingSession("US", "close", Instant.parse("2026-07-15T20:00:00Z").toEpochMilli()));
        assertFalse(MarketCalendar.withinTradingSession("US", "close", Instant.parse("2026-07-15T20:01:00Z").toEpochMilli()));

        // Weekend and unknown session checks via epochMs
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "open", saturdayMs));
        assertFalse(MarketCalendar.withinTradingSession("HK", "close", saturdayMs));
        assertFalse(MarketCalendar.withinTradingSession("US", "open", saturdayMs));
        assertTrue(MarketCalendar.withinTradingSession("CRYPTO", "open", saturdayMs));
        assertFalse(MarketCalendar.withinTradingSession("A_SHARE", "unknown", at(CST, 2026, 12, 15, 10, 0).toEpochMilli()));
    }

    @Test
    void openMarketSqlUsesNativeBooleanAndNoLegacyAlias() {
        String sql = MarketCalendar.OPEN_MARKET_SQL;
        assertTrue(sql.startsWith("NOT trading_hours_only OR market = 'CRYPTO'"), sql);
        assertFalse(sql.contains("trading_hours_only = 0"), sql);
        assertTrue(sql.contains("Asia/Shanghai") && sql.contains("Asia/Hong_Kong") && sql.contains("America/New_York"));
        for (Method m : MarketCalendar.class.getDeclaredMethods()) {
            assertFalse("isChinaTradingHours".equals(m.getName()));
        }
    }
}
