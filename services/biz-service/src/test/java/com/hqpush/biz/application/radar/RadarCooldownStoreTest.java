package com.hqpush.biz.application.radar;

import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.StrategyRadarMapper;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;
import org.springframework.data.redis.core.RedisOperations;
import org.springframework.data.redis.core.SessionCallback;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;

import java.time.Duration;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class RadarCooldownStoreTest {

    private static StrategyRadar radar(int cooldown) {
        StrategyRadar r = new StrategyRadar();
        r.setId("01900000-0000-7000-8000-000000000010");
        r.setUserId("01900000-0000-7000-8000-000000000042");
        r.setCooldownSec(cooldown);
        return r;
    }

    @Test
    @SuppressWarnings("unchecked")
    void redisCheckUsesSingleMultiGetForAllSymbols() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> ops = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(ops);
        when(ops.multiGet(anyList())).thenReturn(java.util.Arrays.asList("1", null));
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        RadarCooldownStore store = new RadarCooldownStore(mapper, redis);
        List<Map<String, Object>> rows = List.of(
                Map.of("symbol", "600519"), Map.of("symbol", "000858"));
        List<Map<String, Object>> out = store.filter(radar(60), rows, "radar_enter");
        assertEquals(1, out.size());
        assertEquals("000858", out.get(0).get("symbol"));
        verify(ops, times(1)).multiGet(argThat((java.util.Collection<String> keys) -> {
            java.util.List<String> list = new java.util.ArrayList<>(keys);
            return list.size() == 2
                    && list.get(0).equals("radar:cd:01900000-0000-7000-8000-000000000010:600519")
                    && list.get(1).equals("radar:cd:01900000-0000-7000-8000-000000000010:000858");
        }));
        verify(mapper, never()).recentCoolingSymbols(anyString(), anyString(), anyString(), anyInt());
    }

    @Test
    void pgFallbackUsesSingleBatchQueryForAllSymbols() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        when(mapper.recentCoolingSymbols(eq("01900000-0000-7000-8000-000000000010"),
                eq("radar_enter"), anyString(), eq(60))).thenReturn(List.of("600519"));
        RadarCooldownStore store = new RadarCooldownStore(mapper, null);
        List<Map<String, Object>> rows = List.of(
                Map.of("symbol", "600519"), Map.of("symbol", "000858"), Map.of("symbol", "000001"));
        List<Map<String, Object>> out = store.filter(radar(60), rows, "radar_enter");
        assertEquals(2, out.size());
        ArgumentCaptor<String> arr = ArgumentCaptor.forClass(String.class);
        verify(mapper, times(1)).recentCoolingSymbols(eq("01900000-0000-7000-8000-000000000010"),
                eq("radar_enter"), arr.capture(), eq(60));
        assertTrue(arr.getValue().contains("600519"));
        assertTrue(arr.getValue().contains("000858"));
    }

    @Test
    void markWritesAllKeysInOnePipelineAndSupportsExitKey() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        RedisOperations<String, String> ops = mock(RedisOperations.class);
        ValueOperations<String, String> valueOps = mock(ValueOperations.class);
        when(ops.opsForValue()).thenReturn(valueOps);
        when(redis.executePipelined(any(SessionCallback.class))).thenAnswer(inv -> {
            SessionCallback<?> cb = inv.getArgument(0);
            cb.execute(ops);
            return List.of();
        });
        RadarCooldownStore store = new RadarCooldownStore(mock(StrategyRadarMapper.class), redis);
        store.mark(radar(60), List.of(Map.of("symbol", "600519"), Map.of("symbol", "000858")), "radar_exit");
        verify(redis, times(1)).executePipelined(any(SessionCallback.class));
        verify(valueOps).set(eq("radar:cd:01900000-0000-7000-8000-000000000010:radar_exit:600519"),
                eq("1"), eq(Duration.ofSeconds(60)));
        verify(valueOps).set(eq("radar:cd:01900000-0000-7000-8000-000000000010:radar_exit:000858"),
                eq("1"), eq(Duration.ofSeconds(60)));
    }

    @Test
    void exitCoolingUsesSeparateKeyFromEnter() {
        assertNotEquals(RadarCooldownStore.key("r1", "radar_enter", "600519"),
                RadarCooldownStore.key("r1", "radar_exit", "600519"));
        assertEquals("radar:cd:r1:600519", RadarCooldownStore.key("r1", "radar_enter", "600519"));
    }
}
