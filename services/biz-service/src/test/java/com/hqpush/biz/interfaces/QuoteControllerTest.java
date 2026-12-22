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
        AuthController auth = mock(AuthController.class);
        when(auth.currentUid("Bearer t")).thenReturn("uid-1");
        return new QuoteController(quotes, klines, auth);
    }

    @Test
    void invalidPeriodReturns400WithCode40001() throws Exception {
        KlineService klines = mock(KlineService.class);
        QuoteController c = controller(klines);
        ResponseEntity<Map<String, Object>> resp = c.kline("Bearer t", "A_SHARE", "600519",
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
            ResponseEntity<Map<String, Object>> resp = c.kline("Bearer t", "A_SHARE", "600519",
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
                .kline("Bearer t", "A_SHARE", "600519", 15, null, null, 10);
        assertEquals(200, resp.getStatusCode().value());
        assertEquals(0, resp.getBody().get("code"));
        assertTrue(resp.getBody().get("data") instanceof List<?>);
    }
}
