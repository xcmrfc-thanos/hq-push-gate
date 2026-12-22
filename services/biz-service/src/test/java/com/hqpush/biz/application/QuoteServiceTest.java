package com.hqpush.biz.application;

import org.junit.jupiter.api.Test;
import org.springframework.data.redis.core.SessionCallback;
import org.springframework.data.redis.core.StringRedisTemplate;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.*;

class QuoteServiceTest {

    @Test
    @SuppressWarnings("unchecked")
    void snapshotUsesSinglePipelineAndFiltersEmpty() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        when(redis.executePipelined(any(SessionCallback.class))).thenReturn(List.of(
                Map.of("last_price", "10.0"),
                Map.of(),
                Map.of("last_price", "20.0")));
        QuoteService svc = new QuoteService(redis);
        List<Map<Object, Object>> out = svc.snapshot("A_SHARE", List.of("600519", "000001", "000002"));
        assertEquals(2, out.size());
        assertEquals("10.0", out.get(0).get("last_price"));
        assertEquals("20.0", out.get(1).get("last_price"));
        verify(redis, times(1)).executePipelined(any(SessionCallback.class));
        verify(redis, never()).opsForHash();
    }

    @Test
    void emptySymbolsSkipsRedis() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        QuoteService svc = new QuoteService(redis);
        assertTrue(svc.snapshot("A_SHARE", List.of()).isEmpty());
        verifyNoInteractions(redis);
    }
}
