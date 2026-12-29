package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.KlineService;
import com.hqpush.biz.application.QuoteService;
import org.junit.jupiter.api.Test;
import org.springframework.http.ResponseEntity;

import java.util.List;
import java.util.Map;
import java.util.stream.IntStream;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/** QuoteController 单测：单一 keyword 搜索参数、snapshot 上限与 kline 参数校验。 */
class QuoteControllerTest {

    @Test
    void klineValidatesPeriodAndLimitAndReturnsEnvelope() throws Exception {
        KlineService klines = mock(KlineService.class);
        QuoteController c = new QuoteController(mock(QuoteService.class), klines);

        assertEquals(400, c.kline("uid-1", "A_SHARE", "600519", 7, null, null, 300).getStatusCode().value());
        assertEquals(400, c.kline("uid-1", "A_SHARE", "600519", 1, null, null, 0).getStatusCode().value());

        when(klines.klines("A_SHARE", "600519", 15, null, null, 10)).thenReturn(List.of(Map.of("t", 1L)));
        ResponseEntity<Map<String, Object>> ok = c.kline("uid-1", "A_SHARE", "600519", 15, null, null, 10);
        assertEquals(200, ok.getStatusCode().value());
        assertEquals(0, ok.getBody().get("code"));
    }

    @Test
    void snapshotCapAndSearchKeywordDelegation() {
        QuoteService quotes = mock(QuoteService.class);
        QuoteController c = new QuoteController(quotes, mock(KlineService.class));

        List<String> tooMany = IntStream.rangeClosed(1, 51).mapToObj(i -> String.format("%06d", i)).toList();
        assertThrows(IllegalArgumentException.class, () -> c.snapshot("uid-1", "A_SHARE", tooMany));

        List<Map<String, Object>> rows = List.of(Map.of("symbol", "600519", "name", "贵州茅台"));
        when(quotes.search("600519", "A_SHARE")).thenReturn(rows);
        assertEquals(rows, c.search("uid-1", "600519", "A_SHARE").get("data"));
    }
}
