package com.hqpush.biz.application;

import com.hqpush.biz.domain.SymbolMetaMapper;
import org.apache.ibatis.annotations.Select;
import org.junit.jupiter.api.Test;
import org.springframework.data.redis.core.SessionCallback;
import org.springframework.data.redis.core.StringRedisTemplate;

import java.lang.reflect.Method;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.*;

class QuoteServiceTest {

    private QuoteService service(StringRedisTemplate redis) {
        return new QuoteService(redis, mock(SymbolMetaMapper.class));
    }

    @Test
    @SuppressWarnings("unchecked")
    void snapshotUsesSinglePipelineAndFiltersEmpty() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        when(redis.executePipelined(any(SessionCallback.class))).thenReturn(List.of(
                Map.of("last_price", "10.0"),
                Map.of(),
                Map.of("last_price", "20.0")));
        QuoteService svc = service(redis);
        List<Map<Object, Object>> out = svc.snapshot("A_SHARE", List.of("600519", "000001", "000002"));
        assertEquals(2, out.size());
        assertEquals("10.0", out.get(0).get("last_price"));
        assertEquals("20.0", out.get(1).get("last_price"));
        verify(redis, times(1)).executePipelined(any(SessionCallback.class));
        verify(redis, never()).opsForHash();
    }

    @Test
    @SuppressWarnings("unchecked")
    void snapshotBackfillsSymbolByIndexWhenMiddleSymbolMissing() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        when(redis.executePipelined(any(SessionCallback.class))).thenReturn(List.of(
                Map.of("last_price", "10.0"),
                Map.of(),
                Map.of("last_price", "20.0")));
        QuoteService svc = service(redis);
        List<Map<Object, Object>> out = svc.snapshot("A_SHARE", List.of("600519", "000001", "000002"));
        assertEquals("600519", out.get(0).get("symbol"));
        assertEquals("000002", out.get(1).get("symbol"), "缺失中间标的后剩余标的仍按原索引回填 symbol");
    }

    @Test
    @SuppressWarnings("unchecked")
    void snapshotBackfillsSymbolWhenFirstSymbolMissing() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        when(redis.executePipelined(any(SessionCallback.class))).thenReturn(List.of(
                Map.of(),
                Map.of("last_price", "11.0")));
        QuoteService svc = service(redis);
        List<Map<Object, Object>> out = svc.snapshot("A_SHARE", List.of("600519", "000001"));
        assertEquals(1, out.size());
        assertEquals("000001", out.get(0).get("symbol"));
    }

    @Test
    void emptySymbolsSkipsRedis() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        QuoteService svc = service(redis);
        assertTrue(svc.snapshot("A_SHARE", List.of()).isEmpty());
        verifyNoInteractions(redis);
    }

    @Test
    void searchEscapesLikeWildcardsAndFiltersMarket() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        SymbolMetaMapper meta = mock(SymbolMetaMapper.class);
        when(meta.search("%600\\_5\\%\\\\%", "A_SHARE"))
                .thenReturn(List.of(Map.of("market", "A_SHARE", "symbol", "600519", "name", "贵州茅台")));
        QuoteService svc = new QuoteService(redis, meta);
        List<Map<String, Object>> out = svc.search(" 600_5%\\ ", " A_SHARE ");
        assertEquals(1, out.size());
        assertEquals("600519", out.get(0).get("symbol"));
        assertEquals("600519", out.get(0).get("code"));
        assertEquals("贵州茅台", out.get(0).get("name"));
        verify(meta).search("%600\\_5\\%\\\\%", "A_SHARE");
        verifyNoInteractions(redis);
    }

    @Test
    void searchBlankKeywordReturnsEmptyWithoutDb() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        SymbolMetaMapper meta = mock(SymbolMetaMapper.class);
        QuoteService svc = new QuoteService(redis, meta);
        assertTrue(svc.search(null, "A_SHARE").isEmpty());
        assertTrue(svc.search("   ", "A_SHARE").isEmpty());
        verifyNoInteractions(meta, redis);
    }

    @Test
    void searchNormalizesBlankMarketToNull() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        SymbolMetaMapper meta = mock(SymbolMetaMapper.class);
        when(meta.search("%茅台%", null)).thenReturn(List.of(Map.of("symbol", "600519", "name", "贵州茅台")));
        QuoteService svc = new QuoteService(redis, meta);
        List<Map<String, Object>> out = svc.search("茅台", "  ");
        assertEquals(1, out.size());
        verify(meta).search("%茅台%", null);
    }

    @Test
    void symbolMetaSearchSqlEscapesWildcardsAndLimits20() throws Exception {
        Method m = SymbolMetaMapper.class.getMethod("search", String.class, String.class);
        Select select = m.getAnnotation(Select.class);
        assertNotNull(select);
        String sql = String.join(" ", select.value());
        assertTrue(sql.contains("ESCAPE '\\'"), sql);
        assertTrue(sql.contains("LIMIT 20"), sql);
        assertTrue(sql.contains("market = #{market}"), sql);
        assertTrue(sql.contains("symbol LIKE #{pattern}"), sql);
        assertTrue(sql.contains("name LIKE #{pattern}"), sql);
    }
}
