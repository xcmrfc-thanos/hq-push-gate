package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.KlineService;
import com.hqpush.biz.application.QuoteService;
import org.junit.jupiter.api.Test;
import org.springframework.http.ResponseEntity;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

class QuoteControllerTest {

    private QuoteController controller(KlineService klines) {
        QuoteService quotes = mock(QuoteService.class);
        return new QuoteController(quotes, klines);
    }

    private QuoteController controller(QuoteService quotes, KlineService klines) {
        return new QuoteController(quotes, klines);
    }

    @Test
    void invalidPeriodReturns400WithCode40001() throws Exception {
        KlineService klines = mock(KlineService.class);
        QuoteController c = controller(klines);
        ResponseEntity<Map<String, Object>> resp = c.kline("uid-1", "A_SHARE", "600519",
                7, null, null, 300);
        assertEquals(400, resp.getStatusCode().value());
        assertEquals(40001, resp.getBody().get("code"));
        verifyNoInteractions(klines);
    }

    @Test
    void invalidLimitReturns400WithCode40001() throws Exception {
        KlineService klines = mock(KlineService.class);
        QuoteController c = controller(klines);
        for (int bad : new int[]{0, -1, 1001}) {
            ResponseEntity<Map<String, Object>> resp = c.kline("uid-1", "A_SHARE", "600519",
                    1, null, null, bad);
            assertEquals(400, resp.getStatusCode().value());
            assertEquals(40001, resp.getBody().get("code"));
        }
        verifyNoInteractions(klines);
    }

    @Test
    void validRequestReturnsEnvelope() throws Exception {
        KlineService klines = mock(KlineService.class);
        when(klines.klines("A_SHARE", "600519", 15, null, null, 10))
                .thenReturn(List.of(Map.of("t", 1L)));
        ResponseEntity<Map<String, Object>> resp = controller(klines)
                .kline("uid-1", "A_SHARE", "600519", 15, null, null, 10);
        assertEquals(200, resp.getStatusCode().value());
        assertEquals(0, resp.getBody().get("code"));
        assertTrue(resp.getBody().get("data") instanceof List<?>);
    }

    @Test
    void snapshotRejectsMoreThan50Symbols() {
        KlineService klines = mock(KlineService.class);
        QuoteService quotes = mock(QuoteService.class);
        List<String> tooMany = java.util.stream.IntStream.rangeClosed(1, 51)
                .mapToObj(i -> String.format("%06d", i)).toList();
        assertThrows(IllegalArgumentException.class,
                () -> controller(quotes, klines).snapshot("uid-1", "A_SHARE", tooMany));
        verifyNoInteractions(quotes, klines);
    }

    @Test
    void searchReturnsRealResultsFromService() {
        KlineService klines = mock(KlineService.class);
        QuoteService quotes = mock(QuoteService.class);
        List<Map<String, Object>> rows = List.of(
                Map.of("market", "A_SHARE", "symbol", "600519", "name", "贵州茅台"));
        when(quotes.search("600519", "A_SHARE")).thenReturn(rows);
        Map<String, Object> resp = controller(quotes, klines).search("uid-1", "600519", null, "A_SHARE");
        assertEquals(0, resp.get("code"));
        assertEquals(rows, resp.get("data"));
        verify(quotes).search("600519", "A_SHARE");
    }

    @Test
    void searchAcceptsQAliasWhenKeywordMissing() {
        KlineService klines = mock(KlineService.class);
        QuoteService quotes = mock(QuoteService.class);
        when(quotes.search("茅台", null)).thenReturn(List.of(Map.of("symbol", "600519")));
        Map<String, Object> resp = controller(quotes, klines).search("uid-1", " ", "茅台", null);
        assertEquals(0, resp.get("code"));
        verify(quotes).search("茅台", null);
    }
}
