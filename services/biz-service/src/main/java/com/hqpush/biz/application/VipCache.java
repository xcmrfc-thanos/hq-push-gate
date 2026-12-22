package com.hqpush.biz.application;

import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Component;

import java.time.Duration;
import java.util.Date;

/**
 * user_vip Redis 缓存（B22：套餐复核器数据源 + 销 docs/12 §2.6 U2 项）。
 * 键 {@code user_vip:{id}}，值格式 {@code planType|expireEpochSec}（expire 空/0 = 无期限）；
 * 写路径（grant / expireOverdue / planOf 回填）维护，TTL 24h（消除 5min 过期与复核周期
 * 的 TTL 逻辑悖论；降级/注销走显式 free|0 墓碑覆盖）。
 * ws-gateway 复核器按同一格式读取（repository.RedisUserVipStore），因此主键值格式保持不变；
 * 附加元数据键 {@code user_vip:meta:{id}} 缓存 channelDefault|expireEpochMillis，供 biz-service
 * 在缓存命中时完整还原 UserVip，避免再回查 PostgreSQL。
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

    /** 缓存中完整套餐快照（planType / channelDefault / expireTime 毫秒精度）。 */
    public record CachedVip(String planType, String channelDefault, Date expireTime) {
    }

    /** 读缓存套餐；无缓存/格式非法返回 null；expire 已过按 free（与 ws-gateway 判定一致）。 */
    public String planType(String userId) {
        String v = redis.opsForValue().get(PREFIX + userId);
        if (v == null || v.isEmpty()) {
            return null;
        }
        String pt = v;
        long exp = 0;
        int bar = v.indexOf('|');
        if (bar >= 0) {
            pt = v.substring(0, bar);
            String es = v.substring(bar + 1);
            if (!es.isEmpty()) {
                try {
                    exp = Long.parseLong(es);
                } catch (NumberFormatException e) {
                    return null;
                }
            }
        }
        if (pt.isEmpty()) {
            return null;
        }
        if (exp > 0 && exp * 1000L <= System.currentTimeMillis()) {
            return "free";
        }
        return pt;
    }

    /** 读取完整缓存快照；主值缺失/格式非法或元数据缺失时返回 null（调用方回源并回填）。 */
    public CachedVip get(String userId) {
        String v = redis.opsForValue().get(PREFIX + userId);
        if (v == null || v.isEmpty()) {
            return null;
        }
        String pt = v;
        long exp = 0;
        int bar = v.indexOf('|');
        if (bar >= 0) {
            pt = v.substring(0, bar);
            String es = v.substring(bar + 1);
            if (!es.isEmpty()) {
                try {
                    exp = Long.parseLong(es);
                } catch (NumberFormatException e) {
                    return null;
                }
            }
        }
        if (pt.isEmpty()) {
            return null;
        }
        String meta = redis.opsForValue().get(META_PREFIX + userId);
        if (meta == null || meta.isBlank()) {
            return null;
        }
        String channel = "email";
        long expireMs = 0;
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
        String effective = (exp > 0 && exp * 1000L <= System.currentTimeMillis()) ? "free" : pt;
        Date expireTime = expireMs > 0 ? new Date(expireMs)
                : (exp > 0 ? new Date(exp * 1000L) : null);
        return new CachedVip(effective, channel, expireTime);
    }

    /** 写缓存（grant / expireOverdue / planOf 回填共用；expire=null 表示无期限）。 */
    public void set(String userId, String planType, Date expire) {
        set(userId, planType, expire, "email");
    }

    /** 写缓存并保存完整 channelDefault/expireTime 元数据（毫秒精度）。 */
    public void set(String userId, String planType, Date expire, String channelDefault) {
        long exp = expire == null ? 0 : expire.getTime() / 1000;
        redis.opsForValue().set(PREFIX + userId, planType + "|" + (exp == 0 ? "" : exp), TTL);
        String channel = channelDefault == null || channelDefault.isBlank() ? "email" : channelDefault;
        long expireMs = expire == null ? 0 : expire.getTime();
        redis.opsForValue().set(META_PREFIX + userId,
                channel + "|" + (expireMs == 0 ? "" : expireMs), TTL);
    }

    /** 清除用户套餐缓存（账号注销/降级/数据删除时调用）：写入降级墓碑 free|0（TTL 24h）。 */
    public void evict(String userId) {
        redis.opsForValue().set(PREFIX + userId, "free|0", TTL);
        redis.opsForValue().set(META_PREFIX + userId, "email|", TTL);
    }

    /** 由套餐档位物化 UserVip（配额按 docs/10 §3.1 硬编码档位推导；到期判定在 planType 已处理）。 */
    public static com.hqpush.biz.domain.UserVip materialize(String userId, String planType) {
        return materialize(userId, planType, "email", null);
    }

    /** 缓存命中时以库中真实 channelDefault/expireTime 回填，避免脱敏/展示被默认值覆盖。 */
    public static com.hqpush.biz.domain.UserVip materialize(String userId, String planType,
                                                            String channelDefault, Date expireTime) {
        CommerceService.Tier t = CommerceService.tier(planType);
        com.hqpush.biz.domain.UserVip v = new com.hqpush.biz.domain.UserVip();
        v.setUserId(userId);
        v.setPlanType(planType);
        v.setH5MaxSub(t.h5());
        v.setApiMaxSub(t.api());
        v.setAllowSms(t.sms());
        v.setChannelDefault(channelDefault == null || channelDefault.isBlank() ? "email" : channelDefault);
        v.setExpireTime(expireTime);
        return v;
    }
}
