package com.hqpush.biz.application.radar;

import java.time.DayOfWeek;
import java.time.LocalTime;
import java.time.ZoneId;
import java.time.ZonedDateTime;
import java.util.Locale;

/**
 * 多市场交易时段唯一事实源：Java 门控与 Mapper SQL 门控均由此处维护。
 *
 * <p>A 股 09:25~11:30 / 13:00~15:00（Asia/Shanghai），港股 09:30~12:00 / 13:00~16:00
 * （Asia/Hong_Kong），美股 09:30~16:00（America/New_York），加密市场 7×24。</p>
 */
public final class MarketCalendar {

    private static final ZoneId CST = ZoneId.of("Asia/Shanghai");
    private static final ZoneId HKT = ZoneId.of("Asia/Hong_Kong");
    private static final ZoneId NY = ZoneId.of("America/New_York");

    /**
     * 与 Java 判定一致的“当前开市市场”SQL 片段（PostgreSQL，供 listDueActive 在库侧过滤，
     * 防止休市市场占满 LIMIT 饿死开市市场）。
     */
    public static final String OPEN_MARKET_SQL =
            "trading_hours_only = 0 OR market = 'CRYPTO' "
            + "OR (market = 'A_SHARE' AND EXTRACT(ISODOW FROM (NOW() AT TIME ZONE 'Asia/Shanghai')) BETWEEN 1 AND 5 "
            + "AND (((NOW() AT TIME ZONE 'Asia/Shanghai')::time >= TIME '09:25' AND (NOW() AT TIME ZONE 'Asia/Shanghai')::time <= TIME '11:30') "
            + "OR ((NOW() AT TIME ZONE 'Asia/Shanghai')::time >= TIME '13:00' AND (NOW() AT TIME ZONE 'Asia/Shanghai')::time <= TIME '15:00'))) "
            + "OR (market = 'HK' AND EXTRACT(ISODOW FROM (NOW() AT TIME ZONE 'Asia/Hong_Kong')) BETWEEN 1 AND 5 "
            + "AND (((NOW() AT TIME ZONE 'Asia/Hong_Kong')::time >= TIME '09:30' AND (NOW() AT TIME ZONE 'Asia/Hong_Kong')::time <= TIME '12:00') "
            + "OR ((NOW() AT TIME ZONE 'Asia/Hong_Kong')::time >= TIME '13:00' AND (NOW() AT TIME ZONE 'Asia/Hong_Kong')::time <= TIME '16:00'))) "
            + "OR (market = 'US' AND EXTRACT(ISODOW FROM (NOW() AT TIME ZONE 'America/New_York')) BETWEEN 1 AND 5 "
            + "AND ((NOW() AT TIME ZONE 'America/New_York')::time >= TIME '09:30' AND (NOW() AT TIME ZONE 'America/New_York')::time <= TIME '16:00'))";

    private MarketCalendar() {
    }

    /** A 股交易时段门控（兼容旧调用；等价 isTradingHours("A_SHARE", now)）。 */
    public static boolean isChinaTradingHours(ZonedDateTime cstNow) {
        return isTradingHours("A_SHARE", cstNow);
    }

    public static boolean isTradingHours(String market) {
        return isTradingHours(market, ZonedDateTime.now());
    }

    /** 多市场交易时段门控：A_SHARE/HK/US 按交易所本地时区，CRYPTO 7×24。 */
    public static boolean isTradingHours(String market, ZonedDateTime now) {
        String mkt = market == null ? "A_SHARE" : market.trim().toUpperCase(Locale.ROOT);
        switch (mkt) {
            case "CRYPTO":
                return true;
            case "HK": {
                ZonedDateTime t = now.withZoneSameInstant(HKT);
                return inWeekdayWindow(t, 9, 30, 12, 0) || inWeekdayWindow(t, 13, 0, 16, 0);
            }
            case "US": {
                ZonedDateTime t = now.withZoneSameInstant(NY);
                return inWeekdayWindow(t, 9, 30, 16, 0);
            }
            case "A_SHARE":
            default: {
                ZonedDateTime t = now.withZoneSameInstant(CST);
                return inWeekdayWindow(t, 9, 25, 11, 30) || inWeekdayWindow(t, 13, 0, 15, 0);
            }
        }
    }

    private static boolean inWeekdayWindow(ZonedDateTime t, int startHour, int startMin, int endHour, int endMin) {
        DayOfWeek dow = t.getDayOfWeek();
        if (dow == DayOfWeek.SATURDAY || dow == DayOfWeek.SUNDAY) {
            return false;
        }
        LocalTime lt = t.toLocalTime();
        LocalTime start = LocalTime.of(startHour, startMin);
        LocalTime end = LocalTime.of(endHour, endMin);
        return !lt.isBefore(start) && !lt.isAfter(end);
    }
}
