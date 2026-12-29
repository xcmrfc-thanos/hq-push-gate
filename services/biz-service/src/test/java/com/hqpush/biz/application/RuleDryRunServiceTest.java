package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.BadRequestException;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/**
 * 规则试算服务单测（拆分 3/3）：验证委托 hq-rule-core 的标量、指标、涨停与组合求值。
 */
class RuleDryRunServiceTest {

    @Test
    void evaluatesPriceAboveAndReturnsSnapshotTelemetry() {
        QuoteService quotes = Mockito.mock(QuoteService.class);
        when(quotes.snapshot("A_SHARE", List.of("600519"))).thenReturn(List.of(
                Map.of("last", "1500", "pct", "3.5", "vol", "1000", "amount", "200000")));
        RuleDryRunService svc = new RuleDryRunService(quotes);

        Map<String, Object> hit = svc.dryRun("a_share", " 600519 ", "price_above", "{\"threshold\":1400}");
        assertEquals(true, hit.get("matched"));
        assertEquals(1500.0, hit.get("currentPrice"));
        assertEquals(3.5, hit.get("currentPct"));
        assertEquals(1000.0, hit.get("currentVolume"));
        assertEquals(200000.0, hit.get("currentAmount"));
        assertNotNull(hit.get("reason"));

        Map<String, Object> miss = svc.dryRun("A_SHARE", "600519", "PRICE_ABOVE", "{\"threshold\":1600}");
        assertEquals(false, miss.get("matched"));
    }

    @Test
    void evaluatesIndicatorsAmplitudeLimitUpAndCompositeViaRuleCore() {
        QuoteService quotes = Mockito.mock(QuoteService.class);
        when(quotes.snapshot("A_SHARE", List.of("600519"))).thenReturn(List.of(
                Map.of("last", "1550", "pre_close", "1400", "amplitude", "6.5", "vol", "1000", "amount", "500000")));
        RuleDryRunService svc = new RuleDryRunService(quotes);

        assertEquals(true, svc.dryRun("A_SHARE", "600519", "INDICATOR",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":5}").get("matched"));
        assertEquals(false, svc.dryRun("A_SHARE", "600519", "INDICATOR",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":8}").get("matched"));
        assertEquals(true, svc.dryRun("A_SHARE", "600519", "PCT_CHANGE",
                "{\"threshold\":9.8,\"direction\":\"up\",\"limit\":true}").get("matched"));
        assertEquals(true, svc.dryRun("A_SHARE", "600519", "INDICATOR",
                "{\"indicator\":\"LIMIT_UP\",\"threshold\":9.8}").get("matched"));
        assertEquals(true, svc.dryRun("A_SHARE", "600519", "INDICATOR",
                "{\"indicator\":\"COMPOSITE\",\"all\":[{\"type\":\"PRICE_ABOVE\",\"threshold\":1500},{\"type\":\"AMOUNT_ABOVE\",\"threshold\":100000}]}")
                .get("matched"));
    }

    @Test
    void handlesMissingSnapshotAndRejectsInvalidInput() {
        QuoteService quotes = Mockito.mock(QuoteService.class);
        when(quotes.snapshot("A_SHARE", List.of("600519"))).thenReturn(List.of());
        RuleDryRunService svc = new RuleDryRunService(quotes);

        Map<String, Object> empty = svc.dryRun("A_SHARE", "600519", "PRICE_ABOVE", "{\"threshold\":1400}");
        assertEquals(false, empty.get("matched"));
        assertEquals("no quote snapshot", empty.get("reason"));
        assertNull(empty.get("currentPrice"));

        assertThrows(BadRequestException.class,
                () -> svc.dryRun("A_SHARE", "600519", "PRICE_ABOVE", "{\"threshold\":-1}"));
        assertThrows(BadRequestException.class,
                () -> svc.dryRun("INVALID", "600519", "PRICE_ABOVE", "{\"threshold\":1}"));
    }
}
