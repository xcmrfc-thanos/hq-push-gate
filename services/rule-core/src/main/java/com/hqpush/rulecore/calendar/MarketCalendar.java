package com.hqpush.rulecore.calendar;

import java.time.DayOfWeek;
import java.time.Instant;
import java.time.LocalTime;
import java.time.ZoneId;
import java.time.ZonedDateTime;
import java.util.Locale;
import java.util.Objects;

/**
 * 多市场交易时段唯一事实源（参见 {@code docs/architecture/03-data-and-contracts.md}）。
 *
 * <p>各市场采用交易所本地时区（自动处理美股夏令时/冬令时 DST），包含午休分段与少量集合竞价/收盘缓冲：</p>
 * <ul>
 *   <li>{@code A_SHARE}（{@code Asia/Shanghai}）：工作日 09:25–11:35 / 13:00–15:05</li>
 *   <li>{@code HK}（{@code Asia/Hong_Kong}）：工作日 09:20–12:00 / 13:00–16:05</li>
 *   <li>{@code US}（{@code America/New_York}，自动 DST）：工作日 09:30–16:00</li>
 *   <li>{@code CRYPTO}：7×24 全天候交易</li>
 * </ul>
 */
public final class MarketCalendar {

    private static final ZoneId CST = ZoneId.of("Asia/Shanghai");
    private static final ZoneId HKT = ZoneId.of("Asia/Hong_Kong");
    private static final ZoneId NY = ZoneId.of("America/New_York");

    private static final LocalTime A_MORNING_START = LocalTime.of(9, 25);
    private static final LocalTime A_MORNING_END = LocalTime.of(11, 35);
    private static final LocalTime A_AFTERNOON_START = LocalTime.of(13, 0);
    private static final LocalTime A_AFTERNOON_END = LocalTime.of(15, 5);

    private static final LocalTime HK_MORNING_START = LocalTime.of(9, 20);
    private static final LocalTime HK_MORNING_END = LocalTime.of(12, 0);
    private static final LocalTime HK_AFTERNOON_START = LocalTime.of(13, 0);
    private static final LocalTime HK_AFTERNOON_END = LocalTime.of(16, 5);

    private static final LocalTime US_OPEN = LocalTime.of(9, 30);
    private static final LocalTime US_CLOSE = LocalTime.of(16, 0);

    /** 与 Java 判定一致的 PostgreSQL 开市过滤 SQL 片段（原生 BOOLEAN 列）。 */
    public static final String OPEN_MARKET_SQL =
            "NOT trading_hours_only OR market = 'CRYPTO' "
            + "OR (market = 'A_SHARE' AND EXTRACT(ISODOW FROM (NOW() AT TIME ZONE 'Asia/Shanghai')) BETWEEN 1 AND 5 "
            + "AND (((NOW() AT TIME ZONE 'Asia/Shanghai')::time >= TIME '09:25' AND (NOW() AT TIME ZONE 'Asia/Shanghai')::time <= TIME '11:35') "
            + "OR ((NOW() AT TIME ZONE 'Asia/Shanghai')::time >= TIME '13:00' AND (NOW() AT TIME ZONE 'Asia/Shanghai')::time <= TIME '15:05'))) "
            + "OR (market = 'HK' AND EXTRACT(ISODOW FROM (NOW() AT TIME ZONE 'Asia/Hong_Kong')) BETWEEN 1 AND 5 "
            + "AND (((NOW() AT TIME ZONE 'Asia/Hong_Kong')::time >= TIME '09:20' AND (NOW() AT TIME ZONE 'Asia/Hong_Kong')::time <= TIME '12:00') "
            + "OR ((NOW() AT TIME ZONE 'Asia/Hong_Kong')::time >= TIME '13:00' AND (NOW() AT TIME ZONE 'Asia/Hong_Kong')::time <= TIME '16:05'))) "
            + "OR (market = 'US' AND EXTRACT(ISODOW FROM (NOW() AT TIME ZONE 'America/New_York')) BETWEEN 1 AND 5 "
            + "AND ((NOW() AT TIME ZONE 'America/New_York')::time >= TIME '09:30' AND (NOW() AT TIME ZONE 'America/New_York')::time <= TIME '16:00'))";

    private MarketCalendar() {}

    /** 判断当前系统时刻是否处于指定市场的交易时段内。 */
    public static boolean isTradingHours(String market) {
        return isTradingHours(market, Instant.now());
    }

    /** 判断指定毫秒时间戳是否处于指定市场的交易时段内。 */
    public static boolean isTradingHours(String market, long epochMs) {
        return isTradingHours(market, Instant.ofEpochMilli(epochMs));
    }

    /** 判断指定带时区时刻是否处于指定市场的交易时段内。 */
    public static boolean isTradingHours(String market, ZonedDateTime now) {
        Objects.requireNonNull(now, "now");
        return isTradingHours(market, now.toInstant());
    }

    /** 判断指定 {@link Instant} 是否处于指定市场的交易时段内（工作日且在开市窗口内，CRYPTO 恒为 true）。 */
    public static boolean isTradingHours(String market, Instant now) {
        Objects.requireNonNull(now, "now");
        String mkt = normalizeMarket(market);
        if ("CRYPTO".equals(mkt)) {
            return true;
        }
        ZonedDateTime local = now.atZone(zoneOf(mkt));
        if (isWeekend(local)) {
            return false;
        }
        LocalTime t = local.toLocalTime();
        return switch (mkt) {
            case "HK" -> inRange(t, HK_MORNING_START, HK_MORNING_END)
                    || inRange(t, HK_AFTERNOON_START, HK_AFTERNOON_END);
            case "US" -> inRange(t, US_OPEN, US_CLOSE);
            default -> inRange(t, A_MORNING_START, A_MORNING_END)
                    || inRange(t, A_AFTERNOON_START, A_AFTERNOON_END);
        };
    }

    /** 按规则叠加 {@code session}（open / close / all）判定指定毫秒时间戳是否命中时段。 */
    public static boolean withinTradingSession(String market, String session, long epochMs) {
        if (session == null || session.isEmpty() || "all".equalsIgnoreCase(session)) {
            return true;
        }
        return withinTradingSession(market, session, Instant.ofEpochMilli(epochMs));
    }

    /**
     * 按规则叠加 {@code session}（open / close / all）判定指定 {@link Instant} 是否命中时段。
     *
     * <p>{@code CRYPTO} 恒返回 {@code true}；{@code session="all"} 或空不做时段与周末拦截；
     * {@code open}/{@code close} 在工作日内按早/午盘窗口校验，周末返回 {@code false}；未知值返回 {@code false}。</p>
     */
    public static boolean withinTradingSession(String market, String session, Instant now) {
        Objects.requireNonNull(now, "now");
        if (session == null || session.isEmpty() || "all".equalsIgnoreCase(session)) {
            return true;
        }
        String mkt = normalizeMarket(market);
        if ("CRYPTO".equals(mkt)) {
            return true;
        }
        String sess = session.isBlank()
                ? "all"
                : session.trim().toLowerCase(Locale.ROOT);
        if ("all".equals(sess)) {
            return true;
        }
        ZonedDateTime local = now.atZone(zoneOf(mkt));
        if (isWeekend(local)) {
            return false;
        }
        LocalTime t = local.toLocalTime();
        if ("open".equals(sess)) {
            return switch (mkt) {
                case "HK" -> inRange(t, HK_MORNING_START, HK_MORNING_END);
                case "US" -> inRange(t, US_OPEN, US_CLOSE);
                default -> inRange(t, A_MORNING_START, A_MORNING_END);
            };
        }
        if ("close".equals(sess)) {
            return switch (mkt) {
                case "HK" -> inRange(t, HK_AFTERNOON_START, HK_AFTERNOON_END);
                case "US" -> inRange(t, US_OPEN, US_CLOSE);
                default -> inRange(t, A_AFTERNOON_START, A_AFTERNOON_END);
            };
        }
        return false;
    }

    private static String normalizeMarket(String market) {
        if (market == null || market.isBlank()) {
            return "A_SHARE";
        }
        return market.trim().toUpperCase(Locale.ROOT);
    }

    private static ZoneId zoneOf(String normalizedMarket) {
        return switch (normalizedMarket) {
            case "HK" -> HKT;
            case "US" -> NY;
            default -> CST;
        };
    }

    private static boolean isWeekend(ZonedDateTime zdt) {
        DayOfWeek dow = zdt.getDayOfWeek();
        return dow == DayOfWeek.SATURDAY || dow == DayOfWeek.SUNDAY;
    }

    private static boolean inRange(LocalTime t, LocalTime start, LocalTime end) {
        return !t.isBefore(start) && !t.isAfter(end);
    }
}
