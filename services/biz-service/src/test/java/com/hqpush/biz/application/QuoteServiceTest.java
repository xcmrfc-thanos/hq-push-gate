package com.hqpush.biz.application;

import com.hqpush.biz.infrastructure.persistence.SymbolMetaMapper;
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

/** QuoteService Pipeline 快照读取与转义搜索单测。 */
class QuoteServiceTest {

    @Test
    @SuppressWarnings("unchecked")
    void snapshotUsesSinglePipelineAndBackfillsSymbolsByIndex() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        when(redis.executePipelined(any(SessionCallback.class))).thenReturn(List.of(
                Map.of("last_price", "10.0"), Map.of(), Map.of("last_price", "20.0")));
        QuoteService svc = new QuoteService(redis, mock(SymbolMetaMapper.class));

        List<Map<Object, Object>> out = svc.snapshot("A_SHARE", List.of("600519", "000001", "000002"));
        assertEquals(2, out.size());
        assertEquals("600519", out.get(0).get("symbol"));
        assertEquals("000002", out.get(1).get("symbol"));
        verify(redis, times(1)).executePipelined(any(SessionCallback.class));
    }

    @Test
    void searchEscapesWildcardsAndUsesEscapedLikeSql() throws Exception {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        SymbolMetaMapper meta = mock(SymbolMetaMapper.class);
        when(meta.search("%600\\_5\\%\\\\%", "A_SHARE"))
                .thenReturn(List.of(Map.of("market", "A_SHARE", "symbol", "600519", "name", "贵州茅台")));
        QuoteService svc = new QuoteService(redis, meta);

        List<Map<String, Object>> out = svc.search(" 600_5%\\ ", " A_SHARE ");
        assertEquals(1, out.size());
        assertEquals("600519", out.get(0).get("symbol"));
        assertTrue(svc.search("  ", "A_SHARE").isEmpty());

        Method m = SymbolMetaMapper.class.getMethod("search", String.class, String.class);
        String sql = String.join(" ", m.getAnnotation(Select.class).value());
        assertTrue(sql.contains("ESCAPE '\\'"), sql);
        assertTrue(sql.contains("LIMIT 20"), sql);
    }
}
