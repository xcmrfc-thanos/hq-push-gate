package com.hqpush.biz.infrastructure.redis;

import com.hqpush.biz.domain.UserVip;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Component;

import java.time.Duration;
import java.util.Date;

/**
 * 用户套餐 Redis 缓存（与 ws-gateway 权益复核器共享 {@code user_vip:{uid}} 主键格式）。
 *
 * <p>主键值为 {@code planType|expireEpochSec}，附加元数据键 {@code user_vip:meta:{uid}}
 * 缓存 {@code channelDefault|expireEpochMillis}，保证缓存命中时可完整还原 {@link UserVip}。</p>
 */
@Component
public class VipCache {

    public static final String PREFIX = "user_vip:";
    public static final String META_PREFIX = "user_vip:meta:";
    private static final Duration TTL = Duration.ofHours(24);

    private final StringRedisTemplate redis;

    public VipCache(StringRedisTemplate redis) {
        this.redis = redis;
    }

    /** 套餐配额档位值对象。 */
    public record Tier(int h5, int api, boolean sms) {
    }

    /** 缓存完整套餐快照。 */
    public record CachedVip(String planType, String channelDefault, Date expireTime) {
    }

    /** 根据套餐档位返回标准配额（参见 {@code docs/architecture/03-data-and-contracts.md}）。 */
    public static Tier tier(String planType) {
        return switch (planType == null ? "free" : planType) {
            case "vip1" -> new Tier(10, 50, true);
            case "vip2" -> new Tier(20, 100, true);
            case "vip3" -> new Tier(50, 300, true);
            default -> new Tier(5, 20, false);
        };
    }

    /** 读取主缓存套餐类型；过期自动折算为 {@code free}，缺失或损坏返回 {@code null}。 */
    public String planType(String userId) {
        String v = redis.opsForValue().get(PREFIX + userId);
        if (v == null || v.isEmpty()) {
            return null;
        }
        ParsedPrimary parsed = parsePrimary(v);
        if (parsed == null) {
            return null;
        }
        return parsed.effectivePlanType();
    }

    /** 读取完整套餐快照；主键或元数据缺失时返回 {@code null} 以触发回源刷新。 */
    public CachedVip get(String userId) {
        String v = redis.opsForValue().get(PREFIX + userId);
        if (v == null || v.isEmpty()) {
            return null;
        }
        ParsedPrimary parsed = parsePrimary(v);
        if (parsed == null) {
            return null;
        }
        String meta = redis.opsForValue().get(META_PREFIX + userId);
        if (meta == null || meta.isBlank()) {
            return null;
        }
        String channel = "email";
        long expireMs = 0L;
        int mbar = meta.indexOf('|');
        if (mbar < 0) {
            channel = meta.trim();
        } else {
            String ch = meta.substring(0, mbar).trim();
            if (!ch.isEmpty()) {
                channel = ch;
            }
            String ms = meta.substring(mbar + 1).trim();
            if (!ms.isEmpty()) {
                try {
                    expireMs = Long.parseLong(ms);
                } catch (NumberFormatException e) {
                    return null;
                }
            }
        }
        Date expireTime = expireMs > 0 ? new Date(expireMs)
                : (parsed.expireEpochSec() > 0 ? new Date(parsed.expireEpochSec() * 1000L) : null);
        return new CachedVip(parsed.effectivePlanType(), channel, expireTime);
    }

    /** 写入完整套餐缓存（保留调用方传入的 {@code channelDefault} 与毫秒精度 {@code expire}）。 */
    public void set(String userId, String planType, Date expire, String channelDefault) {
        long expSec = expire == null ? 0L : expire.getTime() / 1000L;
        redis.opsForValue().set(PREFIX + userId, planType + "|" + (expSec == 0L ? "" : expSec), TTL);
        String channel = (channelDefault == null || channelDefault.isBlank()) ? "email" : channelDefault.trim();
        long expMs = expire == null ? 0L : expire.getTime();
        redis.opsForValue().set(META_PREFIX + userId, channel + "|" + (expMs == 0L ? "" : expMs), TTL);
    }

    /** 写入注销或降级墓碑（{@code free|0}），24 小时内阻止旧权益残留。 */
    public void evict(String userId) {
        redis.opsForValue().set(PREFIX + userId, "free|0", TTL);
        redis.opsForValue().set(META_PREFIX + userId, "email|", TTL);
    }

    /** 将套餐档位与元数据物化为完整 {@link UserVip} 实例。 */
    public static UserVip materialize(String userId, String planType, String channelDefault, Date expireTime) {
        Tier t = tier(planType);
        UserVip v = new UserVip();
        v.setUserId(userId);
        v.setPlanType(planType);
        v.setH5MaxSub(t.h5());
        v.setApiMaxSub(t.api());
        v.setAllowSms(t.sms());
        v.setChannelDefault((channelDefault == null || channelDefault.isBlank()) ? "email" : channelDefault);
        v.setExpireTime(expireTime);
        return v;
    }

    private record ParsedPrimary(String planType, long expireEpochSec) {
        String effectivePlanType() {
            if (expireEpochSec > 0 && expireEpochSec * 1000L <= System.currentTimeMillis()) {
                return "free";
            }
            return planType;
        }
    }

    private static ParsedPrimary parsePrimary(String raw) {
        String pt = raw;
        long exp = 0L;
        int bar = raw.indexOf('|');
        if (bar >= 0) {
            pt = raw.substring(0, bar);
            String es = raw.substring(bar + 1);
            if (!es.isEmpty()) {
                try {
                    exp = Long.parseLong(es);
                } catch (NumberFormatException e) {
                    return null;
                }
            }
        }
        return pt.isEmpty() ? null : new ParsedPrimary(pt, exp);
    }
}
