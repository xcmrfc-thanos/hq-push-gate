package com.hqpush.biz.application;

import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.StrategyRadarMapper;
import com.hqpush.biz.domain.WebhookEndpoint;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;

import java.time.ZoneId;
import java.time.ZonedDateTime;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class StrategyRadarServiceTest {

    private static StrategyRadar sampleRadar(String lastHitsJson) {
        StrategyRadar r = new StrategyRadar();
        r.setId("01900000-0000-7000-8000-000000000010");
        r.setUserId("01900000-0000-7000-8000-000000000042");
        r.setName("均线多头放量");
        r.setMarket("A_SHARE");
        r.setConditionJson("{\"type\":\"MA_BULL\"}");
        r.setSortBy("pct_desc");
        r.setChannelPrefer("webhook");
        r.setIntervalSec(60);
        r.setStatus(1);
        r.setLastHitsJson(lastHitsJson);
        return r;
    }

    @Test
    void evaluatePushesOnlyNewlyEnteredSymbolsAndLogsDelivery() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        AtomicInteger pushCalls = new AtomicInteger();

        StrategyRadarService svc = new StrategyRadarService(
                mapper, null,
                (mkt, cond, filters, sort, lim) -> List.of(
                        Map.of("symbol", "600519", "name", "贵州茅台", "last", 1500.0, "pct", 3.5),
                        Map.of("symbol", "000858", "name", "五粮液", "last", 140.0, "pct", 2.8)
                ),
                payload -> {
                    pushCalls.incrementAndGet();
                    @SuppressWarnings("unchecked")
                    List<Map<String, Object>> syms = (List<Map<String, Object>>) payload.get("symbols");
                    assertEquals(1, syms.size());
                    assertEquals("000858", syms.get(0).get("symbol"));
                    return Map.of("code", 0, "msg", "ok", "data",
                            Map.of("delivered", true, "status_code", 200, "latency_ms", 42));
                },
                false
        );

        // 上次已命中 600519、000001 → 本次 000858 新入池，000001 离池
        StrategyRadarService.RunOutcome out = svc.evaluate(sampleRadar("[\"600519\",\"000001\"]"), false);
        assertEquals(2, out.hitCount());
        assertEquals(1, out.enteredCount());
        assertEquals(1, out.exitedCount());
        assertTrue(out.pushed());
        assertTrue(out.delivered());
        assertEquals(200, out.statusCode());
        assertEquals(1, pushCalls.get());

        ArgumentCaptor<RadarTriggerLog> cap = ArgumentCaptor.forClass(RadarTriggerLog.class);
        verify(mapper).insertLog(cap.capture());
        assertEquals(1, cap.getValue().getDelivered());
        assertEquals(1, cap.getValue().getHitCount());
        verify(mapper).updateRunState(eq("01900000-0000-7000-8000-000000000010"), eq(2), contains("000858"));
    }

    @Test
    void evaluateSkipsDuplicatePushWhenNoNewEntryAndNotForced() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        AtomicInteger pushCalls = new AtomicInteger();
        StrategyRadarService svc = new StrategyRadarService(
                mapper, null,
                (mkt, cond, filters, sort, lim) -> List.of(Map.of("symbol", "600519", "last", 1500.0, "pct", 3.5)),
                payload -> {
                    pushCalls.incrementAndGet();
                    return Map.of("code", 0);
                },
                false
        );

        StrategyRadarService.RunOutcome out = svc.evaluate(sampleRadar("[\"600519\"]"), false);
        assertEquals(1, out.hitCount());
        assertEquals(0, out.enteredCount());
        assertFalse(out.pushed());
        assertEquals(0, pushCalls.get());
        verify(mapper, never()).insertLog(any());
    }

    @Test
    void evaluateLogsFailureWhenHookFailsOnForcedRun() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        StrategyRadarService svc = new StrategyRadarService(
                mapper, null,
                (mkt, cond, filters, sort, lim) -> List.of(Map.of("symbol", "600519", "last", 1500.0, "pct", 3.5)),
                payload -> Map.of("code", 50312, "msg", "webhook http 500",
                        "data", Map.of("delivered", false, "status_code", 500, "latency_ms", 120)),
                false
        );

        StrategyRadarService.RunOutcome out = svc.evaluate(sampleRadar("[\"600519\"]"), true);
        assertTrue(out.pushed());
        assertFalse(out.delivered());
        assertEquals(500, out.statusCode());
        assertEquals("webhook http 500", out.errorMsg());
        verify(mapper).insertLog(argThat(l -> l.getDelivered() == 0 && Integer.valueOf(500).equals(l.getStatusCode())));
    }

    @Test
    void evaluateFansOutToMultipleEndpointsAndSupportsTradingHoursCheck() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        WebhookEndpointService epSvc = mock(WebhookEndpointService.class);
        WebhookEndpoint ep1 = new WebhookEndpoint();
        ep1.setId("01900000-0000-7000-8000-000000000001");
        ep1.setName("飞书主群");
        ep1.setEndpointType("feishu");
        ep1.setUrl("https://open.feishu.cn/hook/a");
        ep1.setEnabled(1);
        WebhookEndpoint ep2 = new WebhookEndpoint();
        ep2.setId("01900000-0000-7000-8000-000000000002");
        ep2.setName("量化Webhook");
        ep2.setEndpointType("webhook");
        ep2.setUrl("https://quant.example.com/hook");
        ep2.setEnabled(1);
        when(epSvc.resolveOwnedEnabled(eq("01900000-0000-7000-8000-000000000042"), eq(List.of("01900000-0000-7000-8000-000000000001", "01900000-0000-7000-8000-000000000002")))).thenReturn(List.of(ep1, ep2));
        when(epSvc.decryptSecret(any())).thenReturn("sk");

        AtomicInteger pushCalls = new AtomicInteger();
        StrategyRadarService svc = new StrategyRadarService(
                mapper, epSvc,
                (mkt, cond, filters, sort, lim) -> List.of(Map.of("symbol", "600519", "last", 1500.0, "pct", 3.5)),
                payload -> {
                    pushCalls.incrementAndGet();
                    return Map.of("code", 0, "data", Map.of("delivered", true, "status_code", 200, "latency_ms", 15));
                },
                false
        );

        StrategyRadar r = sampleRadar("[]");
        r.setEndpointIdsJson("[\"01900000-0000-7000-8000-000000000001\",\"01900000-0000-7000-8000-000000000002\"]");
        StrategyRadarService.RunOutcome out = svc.evaluate(r, false);
        assertEquals(2, pushCalls.get());
        assertTrue(out.delivered());
        verify(mapper, times(2)).insertLog(any());

        // 周二 10:30 CST 在交易时段内；周六 10:30 不在；周二 20:00 不在
        ZoneId cst = ZoneId.of("Asia/Shanghai");
        assertTrue(StrategyRadarService.isChinaTradingHours(ZonedDateTime.of(2026, 12, 15, 10, 30, 0, 0, cst)));
        assertFalse(StrategyRadarService.isChinaTradingHours(ZonedDateTime.of(2026, 12, 15, 20, 0, 0, 0, cst)));
        assertFalse(StrategyRadarService.isChinaTradingHours(ZonedDateTime.of(2026, 12, 19, 10, 30, 0, 0, cst)));
    }
}
