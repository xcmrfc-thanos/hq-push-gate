package com.hqpush.biz.interfaces.controller;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.SymbolScoreService;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.infrastructure.persistence.SymbolScoreMapper;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;

import java.time.Duration;
import java.time.Instant;
import java.time.LocalDate;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.stream.IntStream;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** 4 维度客观评分服务与控制器单测（单标详情、404、批量上限 200、Redis 短缓存与合规免责声明）。 */
class ScoreControllerAndServiceTest {

    private final ObjectMapper om = new ObjectMapper();
    private SymbolScoreMapper mapper;
    private StringRedisTemplate redis;
    private ValueOperations<String, String> valueOps;
    private SymbolScoreService service;
    private ScoreController controller;

    @BeforeEach
    @SuppressWarnings("unchecked")
    void setup() {
        mapper = mock(SymbolScoreMapper.class);
        redis = mock(StringRedisTemplate.class);
        valueOps = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(valueOps);
        service = new SymbolScoreService(mapper, redis, om);
        controller = new ScoreController(service);
    }

    private static SymbolScoreMapper.ScoreRow row(String symbol, double total) {
        return new SymbolScoreMapper.ScoreRow(
                "A_SHARE", symbol, LocalDate.of(2026, 12, 29),
                total, 80.0, 75.0, 70.0, 85.0,
                "{\"fundamental\":0.25,\"capital\":0.25,\"news\":0.25,\"behavior\":0.25}",
                "{\"roe\":18.5,\"main_net_inflow\":12000000}",
                Instant.parse("2026-12-29T08:00:00Z"));
    }

    @Test
    @SuppressWarnings("unchecked")
    void latestReadsPgCachesAndReturns404WhenMissing() {
        when(valueOps.get("score:latest:A_SHARE:600519")).thenReturn(null);
        when(mapper.findOne("A_SHARE", "600519")).thenReturn(row("600519", 77.5));

        Map<String, Object> env = controller.latest("uid-1", "a_share", "600519");
        assertEquals(0, env.get("code"));
        Map<String, Object> data = (Map<String, Object>) env.get("data");
        assertEquals("A_SHARE", data.get("market"));
        assertEquals("600519", data.get("symbol"));
        assertEquals(77.5, data.get("total_score"));
        assertEquals(80.0, data.get("fundamental_score"));
        assertEquals(75.0, data.get("capital_score"));
        assertEquals(70.0, data.get("news_score"));
        assertEquals(85.0, data.get("behavior_score"));
        assertEquals(SymbolScoreService.DISCLAIMER, data.get("disclaimer"));
        assertNotNull(data.get("weights_json"));
        assertNotNull(data.get("factors_json"));
        verify(valueOps).set(eq("score:latest:A_SHARE:600519"), anyString(), any(Duration.class));

        when(mapper.findOne("A_SHARE", "999999")).thenReturn(null);
        assertThrows(NotFoundException.class, () -> controller.latest("uid-1", "A_SHARE", "999999"));
    }

    @Test
    @SuppressWarnings("unchecked")
    void batchEnforces200LimitMergesCacheWithPgAndIncludesDisclaimer() throws Exception {
        List<String> tooMany = IntStream.rangeClosed(1, 201).mapToObj(i -> String.format("%06d", i)).toList();
        assertThrows(BadRequestException.class,
                () -> controller.batch("uid-1", new ScoreController.BatchScoreRequest("A_SHARE", tooMany)));

        String cached600519 = om.writeValueAsString(Map.of(
                "market", "A_SHARE", "symbol", "600519", "total_score", 77.5,
                "disclaimer", SymbolScoreService.DISCLAIMER));
        when(valueOps.multiGet(List.of("score:latest:A_SHARE:600519", "score:latest:A_SHARE:000001")))
                .thenReturn(Arrays.asList(cached600519, null));
        when(mapper.findBatch("A_SHARE", "{\"000001\"}")).thenReturn(List.of(row("000001", 68.0)));

        Map<String, Object> env = controller.batch("uid-1",
                new ScoreController.BatchScoreRequest("A_SHARE", List.of("600519", "000001", "600519")));
        assertEquals(0, env.get("code"));
        List<Map<String, Object>> list = (List<Map<String, Object>>) env.get("data");
        assertEquals(2, list.size());
        assertEquals("600519", list.get(0).get("symbol"));
        assertEquals("000001", list.get(1).get("symbol"));
        assertEquals(SymbolScoreService.DISCLAIMER, list.get(1).get("disclaimer"));
    }
}
