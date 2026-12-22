package com.hqpush.biz.application;

import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;

import java.time.Duration;
import java.util.Date;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

/** user_vip 缓存（B22）：值格式 planType|expireEpochSec 解析 / 过期按 free / 写格式 / 档位物化。 */
class VipCacheTest {

    private StringRedisTemplate redis;
    private ValueOperations<String, String> valueOps;
    private VipCache cache;

    @BeforeEach
    @SuppressWarnings("unchecked")
    void setup() {
        redis = Mockito.mock(StringRedisTemplate.class);
        valueOps = Mockito.mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(valueOps);
        cache = new VipCache(redis);
    }

    @Test
    void parsesPlanTypeAndExpire() {
        long future = (System.currentTimeMillis() + 3_600_000) / 1000; // 1 小时后
        when(valueOps.get("user_vip:01900000-0000-7000-8000-000000000001")).thenReturn("vip1|" + future);
        assertEquals("vip1", cache.planType("01900000-0000-7000-8000-000000000001"));

        when(valueOps.get("user_vip:01900000-0000-7000-8000-000000000002")).thenReturn("free|");
        assertEquals("free", cache.planType("01900000-0000-7000-8000-000000000002"));

        when(valueOps.get("user_vip:01900000-0000-7000-8000-000000000003")).thenReturn("vip2");
        assertEquals("vip2", cache.planType("01900000-0000-7000-8000-000000000003"));

        when(valueOps.get("user_vip:01900000-0000-7000-8000-000000000004")).thenReturn("free|0");
        assertEquals("free", cache.planType("01900000-0000-7000-8000-000000000004"));
    }

    @Test
    void expiredExpireTreatsAsFree() {
        long past = (System.currentTimeMillis() - 60_000) / 1000; // 1 分钟前过期
        when(valueOps.get("user_vip:01900000-0000-7000-8000-000000000001")).thenReturn("vip3|" + past);
        assertEquals("free", cache.planType("01900000-0000-7000-8000-000000000001"));
    }

    @Test
    void cacheMissAndMalformedReturnNull() {
        when(valueOps.get("user_vip:01900000-0000-7000-8000-000000000001")).thenReturn(null);
        assertNull(cache.planType("01900000-0000-7000-8000-000000000001"));

        when(valueOps.get("user_vip:01900000-0000-7000-8000-000000000002")).thenReturn("|123");
        assertNull(cache.planType("01900000-0000-7000-8000-000000000002"));

        when(valueOps.get("user_vip:01900000-0000-7000-8000-000000000003")).thenReturn("vip1|abc");
        assertNull(cache.planType("01900000-0000-7000-8000-000000000003"));
    }

    @Test
    void writesPlanTypeBarExpireFormat() {
        long future = (System.currentTimeMillis() + 3_600_000) / 1000;
        cache.set("01900000-0000-7000-8000-000000000007", "vip1", new Date(future * 1000));
        verify(valueOps).set("user_vip:01900000-0000-7000-8000-000000000007", "vip1|" + future, Duration.ofHours(24));

        cache.set("01900000-0000-7000-8000-000000000008", "free", null);
        verify(valueOps).set("user_vip:01900000-0000-7000-8000-000000000008", "free|", Duration.ofHours(24));
    }

    @Test
    void evictWritesFreeTombstoneWithLongTtl() {
        cache.evict("01900000-0000-7000-8000-000000000009");
        verify(valueOps).set("user_vip:01900000-0000-7000-8000-000000000009", "free|0", Duration.ofHours(24));
    }

    @Test
    void materializeDerivesTier() {
        var v = VipCache.materialize("01900000-0000-7000-8000-000000000001", "vip1");
        assertEquals("vip1", v.getPlanType());
        assertEquals(10, v.getH5MaxSub());
        assertEquals(50, v.getApiMaxSub());
        assertTrue(v.isAllowSms());

        var f = VipCache.materialize("01900000-0000-7000-8000-000000000002", "free");
        assertEquals(5, f.getH5MaxSub());
        assertEquals(20, f.getApiMaxSub());
        assertFalse(f.isAllowSms());

        Date expire = new Date(1_800_000_000_000L);
        var full = VipCache.materialize("01900000-0000-7000-8000-000000000003", "vip2", "feishu", expire);
        assertEquals("feishu", full.getChannelDefault());
        assertEquals(expire, full.getExpireTime());
        assertEquals("email", VipCache.materialize("01900000-0000-7000-8000-000000000004", "free", "", null)
                .getChannelDefault());
    }

    @Test
    void fullSnapshotReadsCompleteChannelAndMillisecondExpireFromMetaKey() {
        long expireMs = System.currentTimeMillis() + 3_600_000L;
        long expireSec = expireMs / 1000;
        when(valueOps.get("user_vip:01900000-0000-7000-8000-000000000011")).thenReturn("vip2|" + expireSec);
        when(valueOps.get("user_vip:meta:01900000-0000-7000-8000-000000000011"))
                .thenReturn("feishu|" + expireMs);
        VipCache.CachedVip c = cache.get("01900000-0000-7000-8000-000000000011");
        assertNotNull(c);
        assertEquals("vip2", c.planType());
        assertEquals("feishu", c.channelDefault());
        assertEquals(new Date(expireMs), c.expireTime());
    }

    @Test
    void fullSnapshotExpiredPlanResolvesFreeAndMissingMetaFallsBack() {
        long past = (System.currentTimeMillis() - 60_000) / 1000;
        when(valueOps.get("user_vip:01900000-0000-7000-8000-000000000012")).thenReturn("vip3|" + past);
        when(valueOps.get("user_vip:meta:01900000-0000-7000-8000-000000000012"))
                .thenReturn("dd|" + (past * 1000));
        VipCache.CachedVip expired = cache.get("01900000-0000-7000-8000-000000000012");
        assertNotNull(expired);
        assertEquals("free", expired.planType());
        assertEquals("dd", expired.channelDefault());

        when(valueOps.get("user_vip:01900000-0000-7000-8000-000000000013")).thenReturn("vip1|" + past);
        when(valueOps.get("user_vip:meta:01900000-0000-7000-8000-000000000013")).thenReturn(null);
        assertNull(cache.get("01900000-0000-7000-8000-000000000013"));
    }

    @Test
    void fullSetWritesBaseAndMetadataWithMillisecondExpire() {
        long expireMs = 1_900_000_123_456L;
        cache.set("01900000-0000-7000-8000-000000000014", "vip1", new Date(expireMs), "dd");
        verify(valueOps).set("user_vip:01900000-0000-7000-8000-000000000014",
                "vip1|" + (expireMs / 1000), Duration.ofHours(24));
        verify(valueOps).set("user_vip:meta:01900000-0000-7000-8000-000000000014",
                "dd|" + expireMs, Duration.ofHours(24));
    }
}
