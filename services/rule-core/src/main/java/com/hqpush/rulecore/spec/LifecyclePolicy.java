package com.hqpush.rulecore.spec;

import com.hqpush.rulecore.calendar.MarketCalendar;

import java.time.Instant;
import java.util.Objects;

/**
 * 规则叠加生命周期策略：统一封装 {@code once}、{@code session}（open/close/all）与 {@code expire_at}。
 *
 * @param once       是否单次触发
 * @param session    交易时段约束（open / close / all，默认 all）
 * @param expireAtMs 过期毫秒时间戳（<=0 表示永不过期）
 */
public record LifecyclePolicy(boolean once, String session, long expireAtMs) {

    /** 默认无限制生命周期策略。 */
    public static final LifecyclePolicy NONE = new LifecyclePolicy(false, "all", 0L);

    public LifecyclePolicy {
        session = (session == null || session.isBlank()) ? "all" : session;
    }

    /** 判断单次触发规则是否因已触发而被阻断。 */
    public boolean isOnceBlocked(boolean alreadyTriggeredOnce) {
        return once && alreadyTriggeredOnce;
    }

    /** 判断在给定毫秒时间戳下规则是否已过期。 */
    public boolean isExpired(long tsMs) {
        return expireAtMs > 0 && tsMs > expireAtMs;
    }

    /** 判断给定时刻是否处于本策略要求的市场交易时段内。 */
    public boolean withinSession(String market, Instant now) {
        Objects.requireNonNull(now, "now");
        return MarketCalendar.withinTradingSession(market, session, now);
    }

    /** 判断给定毫秒时间戳是否处于本策略要求的市场交易时段内。 */
    public boolean withinSession(String market, long tsMs) {
        return MarketCalendar.withinTradingSession(market, session, tsMs);
    }

    /** 完整生命周期校验（默认 A_SHARE 市场，与实时引擎语义一致）。 */
    public boolean isActive(long tsMs, boolean alreadyTriggeredOnce) {
        return isActive(tsMs, alreadyTriggeredOnce, "A_SHARE");
    }

    /** 按市场时区执行完整生命周期校验：once -> expire_at -> session。 */
    public boolean isActive(long tsMs, boolean alreadyTriggeredOnce, String market) {
        if (isOnceBlocked(alreadyTriggeredOnce)) {
            return false;
        }
        if (isExpired(tsMs)) {
            return false;
        }
        return withinSession(market, tsMs);
    }
}
