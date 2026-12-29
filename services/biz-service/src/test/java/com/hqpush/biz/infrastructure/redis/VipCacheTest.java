package com.hqpush.biz.infrastructure.redis;

import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;

import java.time.Duration;
import java.util.Date;
import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/** VipCache 套餐快照单次 multiGet 读写、过期折算与墓碑驱逐单测。 */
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
    void getUsesSingleMultiGetAndHandlesExpiryAndMalformedValues() {
        long future = (System.currentTimeMillis() + 3_600_000) / 1000;
        long past = (System.currentTimeMillis() - 60_000) / 1000;
        when(valueOps.multiGet(List.of("user_vip:u1", "user_vip:meta:u1")))
                .thenReturn(List.of("vip1|" + future, "email|" + (future * 1000)));
        when(valueOps.multiGet(List.of("user_vip:u2", "user_vip:meta:u2")))
                .thenReturn(List.of("vip3|" + past, "dd|" + (past * 1000)));
        when(valueOps.multiGet(List.of("user_vip:u3", "user_vip:meta:u3")))
                .thenReturn(List.of("|123", "email|"));
        when(valueOps.multiGet(List.of("user_vip:u4", "user_vip:meta:u4")))
                .thenReturn(List.of("vip1|abc", "email|"));

        assertEquals("vip1", cache.get("u1").planType());
        assertEquals("free", cache.get("u2").planType());
        assertNull(cache.get("u3"));
        assertNull(cache.get("u4"));
        verify(valueOps, never()).get(anyString());
    }

    @Test
    void fullSnapshotReadsAndWritesChannelAndMillisecondExpire() {
        long expireMs = System.currentTimeMillis() + 3_600_000L;
        cache.set("u1", "vip2", new Date(expireMs), "feishu");
        verify(valueOps).set("user_vip:u1", "vip2|" + (expireMs / 1000), Duration.ofHours(24));
        verify(valueOps).set("user_vip:meta:u1", "feishu|" + expireMs, Duration.ofHours(24));

        when(valueOps.multiGet(List.of("user_vip:u1", "user_vip:meta:u1")))
                .thenReturn(List.of("vip2|" + (expireMs / 1000), "feishu|" + expireMs));
        VipCache.CachedVip snap = cache.get("u1");
        assertNotNull(snap);
        assertEquals("vip2", snap.planType());
        assertEquals("feishu", snap.channelDefault());
        assertEquals(new Date(expireMs), snap.expireTime());
    }

    @Test
    void evictWritesTombstoneAndMaterializeDerivesTier() {
        cache.evict("u9");
        verify(valueOps).set("user_vip:u9", "free|0", Duration.ofHours(24));
        verify(valueOps).set("user_vip:meta:u9", "email|", Duration.ofHours(24));

        var vip = VipCache.materialize("u1", "vip2", "feishu", null);
        assertEquals(20, vip.getH5MaxSub());
        assertEquals(100, vip.getApiMaxSub());
        assertTrue(vip.isAllowSms());
        assertEquals("feishu", vip.getChannelDefault());
    }
}
