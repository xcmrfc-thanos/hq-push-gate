package com.hqpush.biz.application.radar;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.WebhookEndpointService;
import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.infrastructure.persistence.StrategyRadarMapper;
import com.hqpush.rulecore.calendar.MarketCalendar;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;

import java.time.Clock;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/**
 * 雷达派发器与定时调度器单测（拆分 3/3）：healthStatus/quietHoursJson 门控、endpoint_id 透传与 hq-rule-core 交易日历。
 */
class RadarDispatcherAndSchedulerTest {

    private final RadarJson radarJson = new RadarJson(new ObjectMapper());

    private static StrategyRadar radar() {
        StrategyRadar r = new StrategyRadar();
        r.setId("01900000-0000-7000-8000-000000000010");
        r.setUserId("01900000-0000-7000-8000-000000000042");
        r.setName("radar");
        r.setMarket("A_SHARE");
        r.setChannelPrefer("webhook");
        r.setEndpointIdsJson("[\"ep-1\"]");
        return r;
    }

    private static WebhookEndpoint endpoint(String healthStatus, String quietHoursJson) {
        WebhookEndpoint ep = new WebhookEndpoint();
        ep.setId("ep-1");
        ep.setName("飞书");
        ep.setEndpointType("feishu");
        ep.setUrl("https://open.feishu.cn/hook/a");
        ep.setEnabled(true);
        ep.setHealthStatus(healthStatus);
        ep.setQuietHoursJson(quietHoursJson);
        return ep;
    }

    @Test
    void skipsDegradedEndpointAndQuietHoursUnlessForceNotify() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        WebhookEndpointService epSvc = mock(WebhookEndpointService.class);
        // 23:30 Asia/Shanghai = 15:30 UTC
        Clock nightClock = Clock.fixed(Instant.parse("2026-12-15T15:30:00Z"), ZoneOffset.UTC);
        List<Map<String, Object>> payloads = new ArrayList<>();
        RadarDispatcher dispatcher = new RadarDispatcher(mapper, epSvc, payload -> {
            payloads.add(payload);
            return Map.of("code", 0, "data", Map.of("delivered", true, "status_code", 200));
        }, radarJson, nightClock);

        when(epSvc.resolveOwnedEnabled(anyString(), eq(List.of("ep-1"))))
                .thenReturn(List.of(endpoint("degraded", null)));
        RadarDispatcher.DispatchSummary degradedOut = dispatcher.dispatchGroup(
                radar(), List.of(Map.of("symbol", "600519")), "radar_enter", false);
        assertFalse(degradedOut.pushed());
        assertTrue(payloads.isEmpty());

        when(epSvc.resolveOwnedEnabled(anyString(), eq(List.of("ep-1"))))
                .thenReturn(List.of(endpoint("healthy", "{\"start\":\"22:00\",\"end\":\"08:00\",\"tz\":\"Asia/Shanghai\"}")));
        RadarDispatcher.DispatchSummary quietOut = dispatcher.dispatchGroup(
                radar(), List.of(Map.of("symbol", "600519")), "radar_enter", false);
        assertFalse(quietOut.pushed());
        assertTrue(payloads.isEmpty());

        // forceNotify=true 显式穿透静默时段并透传 endpoint_id
        when(epSvc.decryptSecret(any())).thenReturn("sk");
        RadarDispatcher.DispatchSummary forced = dispatcher.dispatchGroup(
                radar(), List.of(Map.of("symbol", "600519")), "radar_enter", true);
        assertTrue(forced.delivered());
        assertEquals(1, payloads.size());
        assertEquals("ep-1", payloads.get(0).get("endpoint_id"));

        ArgumentCaptor<RadarTriggerLog> cap = ArgumentCaptor.forClass(RadarTriggerLog.class);
        verify(mapper).insertLog(cap.capture());
        assertTrue(cap.getValue().isDelivered());
        assertEquals("ep-1", cap.getValue().getEndpointId());
    }

    @Test
    void schedulerSkipsClosedMarketsAndExecutesOpenMarkets() {
        String closedMarket = List.of("A_SHARE", "HK", "US").stream()
                .filter(m -> !MarketCalendar.isTradingHours(m))
                .findFirst()
                .orElse(null);

        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        RadarExecutionService execSvc = mock(RadarExecutionService.class);
        StrategyRadar crypto = radar();
        crypto.setId("r-crypto");
        crypto.setMarket("CRYPTO");
        crypto.setTradingHoursOnly(true);

        List<StrategyRadar> batch = new ArrayList<>();
        batch.add(crypto);
        if (closedMarket != null) {
            StrategyRadar closed = radar();
            closed.setId("r-closed");
            closed.setMarket(closedMarket);
            closed.setTradingHoursOnly(true);
            batch.add(closed);
        }
        when(mapper.claimDueActive(200)).thenReturn(batch);

        RadarScheduler scheduler = new RadarScheduler(mapper, execSvc, true, 4);
        try {
            scheduler.pollDueRadars();
            verify(execSvc).evaluate(crypto, false);
            if (closedMarket != null) {
                verify(execSvc, never()).evaluate(argThat(r -> "r-closed".equals(r.getId())), anyBoolean());
            }
        } finally {
            scheduler.shutdown();
        }
    }

    @Test
    void schedulerDrainsFullBatchesAndBoundsConcurrencyWithVirtualThreads() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        RadarExecutionService execSvc = mock(RadarExecutionService.class);
        List<StrategyRadar> fullBatch = new ArrayList<>();
        for (int i = 0; i < RadarScheduler.BATCH_LIMIT; i++) {
            StrategyRadar r = radar();
            r.setId("r-full-" + i);
            r.setMarket("CRYPTO");
            r.setTradingHoursOnly(false);
            fullBatch.add(r);
        }
        StrategyRadar tail = radar();
        tail.setId("r-tail");
        tail.setMarket("CRYPTO");
        tail.setTradingHoursOnly(false);
        when(mapper.claimDueActive(RadarScheduler.BATCH_LIMIT))
                .thenReturn(fullBatch)
                .thenReturn(List.of(tail));

        AtomicInteger inFlight = new AtomicInteger();
        AtomicInteger maxInFlight = new AtomicInteger();
        AtomicInteger evaluated = new AtomicInteger();
        when(execSvc.evaluate(any(StrategyRadar.class), eq(false))).thenAnswer(inv -> {
            assertTrue(Thread.currentThread().isVirtual(), "radar evaluation must run on virtual thread");
            int cur = inFlight.incrementAndGet();
            maxInFlight.accumulateAndGet(cur, Math::max);
            evaluated.incrementAndGet();
            try {
                Thread.sleep(2);
            } finally {
                inFlight.decrementAndGet();
            }
            return null;
        });

        RadarScheduler scheduler = new RadarScheduler(mapper, execSvc, true, 4);
        try {
            scheduler.pollDueRadars();
            assertEquals(RadarScheduler.BATCH_LIMIT + 1, evaluated.get());
            assertTrue(maxInFlight.get() <= 4, "semaphore must bound concurrency <= 4, saw " + maxInFlight.get());
            verify(mapper, times(2)).claimDueActive(RadarScheduler.BATCH_LIMIT);
        } finally {
            scheduler.shutdown();
        }
    }
}
