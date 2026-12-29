package com.hqpush.biz.application;

import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;
import org.springframework.data.redis.RedisConnectionFailureException;
import org.springframework.web.client.RestClient;
import com.fasterxml.jackson.databind.ObjectMapper;

import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.Mockito.*;

class KlineServiceTest {

    private HttpServer server;
    private final List<String> queries = new CopyOnWriteArrayList<>();
    private StringRedisTemplate redis;
    private ValueOperations<String, String> ops;
    private KlineService service;

    @BeforeEach
    @SuppressWarnings("unchecked")
    void setUp() throws Exception {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/", exchange -> {
            queries.add(exchange.getRequestURI().getRawQuery());
            byte[] resp = """
                    {"data":[{"begin_ts":1700000000000,"bucket_ms":1700000000000,
                      "open":1.0,"high":2.0,"low":0.5,"close":1.5,"volume":100.0,"amount":200.0}]}
                    """.getBytes(StandardCharsets.UTF_8);
            exchange.getResponseHeaders().set("Content-Type", "application/json");
            exchange.sendResponseHeaders(200, resp.length);
            try (OutputStream os = exchange.getResponseBody()) {
                os.write(resp);
            }
        });
        server.start();
        redis = mock(StringRedisTemplate.class);
        ops = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(ops);
        RestClient ck = RestClient.builder()
                .baseUrl("http://127.0.0.1:" + server.getAddress().getPort())
                .build();
        service = new KlineService(ck, redis, new ObjectMapper());
    }

    @AfterEach
    void tearDown() {
        if (server != null) {
            server.stop(0);
        }
    }

    private static String param(String rawQuery, String name) {
        if (rawQuery == null) {
            return null;
        }
        Matcher m = Pattern.compile("(?:^|&)param_" + name + "=([^&]*)").matcher(rawQuery);
        if (!m.find()) {
            return null;
        }
        return URLDecoder.decode(m.group(1), StandardCharsets.UTF_8);
    }

    private static String decodedQuerySql(String rawQuery) {
        if (rawQuery == null) {
            return "";
        }
        Matcher m = Pattern.compile("(?:^|&)query=([^&]*)").matcher(rawQuery);
        return m.find() ? URLDecoder.decode(m.group(1), StandardCharsets.UTF_8) : "";
    }

    @Test
    void latestModeUsesBoundedLookbackWindowAndGroupByArgMaxWithoutRowNumber() throws Exception {
        when(ops.get(anyString())).thenReturn(null);
        List<Map<String, Object>> bars = service.klines("A_SHARE", "600519", 1, null, null, 1);
        assertEquals(1, bars.size());
        assertEquals(1, queries.size(), "sufficient first window must not expand to full scan");
        String sql = decodedQuerySql(queries.get(0));
        assertTrue(sql.contains("GROUP BY begin_ts"), sql);
        assertTrue(sql.contains("argMax(close, ingest_version)"), sql);
        assertFalse(sql.contains("row_number()"), sql);
        long lo = Long.parseLong(param(queries.get(0), "lo"));
        long hi = Long.parseLong(param(queries.get(0), "hi"));
        long now = System.currentTimeMillis();
        assertTrue(lo > now - 15L * 24 * 3600 * 1000, "1m latest should start within ~14d window");
        assertTrue(hi > now - 5_000 && hi - lo >= 14L * 24 * 3600 * 1000);
        verify(ops, times(1)).get("kline:hist:A_SHARE:600519:1:1");
        verify(ops, times(1)).set(eq("kline:hist:A_SHARE:600519:1:1"), anyString(), eq(Duration.ofSeconds(60)));
    }

    @Test
    void dailyPeriodQueriesStockDailyDirectly() throws Exception {
        when(ops.get(anyString())).thenReturn(null);
        List<Map<String, Object>> bars = service.klines("A_SHARE", "600519", 1440, null, null, 30);
        assertEquals(1, bars.size());
        assertEquals(1, queries.size());
        String sql = decodedQuerySql(queries.get(0));
        assertTrue(sql.contains("FROM stock_daily"), sql);
        assertTrue(sql.contains("GROUP BY date"), sql);
        assertTrue(sql.contains("argMax(open, ingest_version)"), sql);
        assertFalse(sql.contains("kline_local"), sql);
        assertFalse(sql.contains("row_number()"), sql);
    }

    @Test
    void rollupLatestModeUsesBoundedWindowAndNoRowNumber() throws Exception {
        when(ops.get(anyString())).thenReturn(null);
        List<Map<String, Object>> bars = service.klines("A_SHARE", "600519", 15, null, null, 1);
        assertEquals(1, bars.size());
        assertEquals(1, queries.size());
        String sql = decodedQuerySql(queries.get(0));
        assertTrue(sql.contains("GROUP BY begin_ts"), sql);
        assertFalse(sql.contains("row_number()"), sql);
        assertNotNull(param(queries.get(0), "bkt"));
        assertTrue(Long.parseLong(param(queries.get(0), "lo")) > 0);
    }

    @Test
    void explicitPagingBypassesCacheAndUsesRequestedRange() throws Exception {
        List<Map<String, Object>> bars = service.klines("A_SHARE", "600519", 1,
                1700000000000L, 1700000600000L, 10);
        assertEquals(1, bars.size());
        verify(redis, never()).opsForValue();
        assertEquals("1700000000000", param(queries.get(0), "lo"));
        assertEquals("1700000600000", param(queries.get(0), "hi"));
    }

    @Test
    void redisFailureFallsBackToClickHouse() throws Exception {
        when(ops.get(anyString())).thenThrow(new RedisConnectionFailureException("redis down"));
        List<Map<String, Object>> bars = service.klines("A_SHARE", "600519", 1, null, null, 1);
        assertEquals(1, bars.size());
        assertEquals(1, queries.size());
    }

    @Test
    void invalidPeriodAndLimitRejected() {
        assertThrows(IllegalArgumentException.class,
                () -> service.klines("A_SHARE", "600519", 7, null, null, 10));
        assertThrows(IllegalArgumentException.class,
                () -> service.klines("A_SHARE", "600519", 1, null, null, 0));
        assertThrows(IllegalArgumentException.class,
                () -> service.klines("A_SHARE", "600519", 1, null, null, 1001));
        assertTrue(queries.isEmpty());
    }

    @Test
    void lookbackWindowScalesWithPeriodAndLimitAndIsClamped() {
        assertEquals(14L * 24 * 3600 * 1000, KlineService.initialLookbackMs(1, 300));
        assertEquals(90L * 24 * 3600 * 1000, KlineService.initialLookbackMs(1440, 300));
        long mid = KlineService.initialLookbackMs(60, 200);
        assertTrue(mid > 14L * 24 * 3600 * 1000 && mid < 90L * 24 * 3600 * 1000);
    }
}
