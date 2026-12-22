package com.hqpush.biz.application;

import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.StrategyRadarMapper;
import com.hqpush.biz.domain.WebhookEndpoint;
import org.apache.ibatis.annotations.Select;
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
    void evaluatePushesNewlyEnteredAndExitedSymbolsAndLogsDelivery() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        AtomicInteger pushCalls = new AtomicInteger();
        List<Map<String, Object>> payloads = new java.util.ArrayList<>();

        StrategyRadarService svc = new StrategyRadarService(
                mapper, null,
                (mkt, cond, filters, sort, lim) -> List.of(
                        Map.of("symbol", "600519", "name", "贵州茅台", "last", 1500.0, "pct", 3.5),
                        Map.of("symbol", "000858", "name", "五粮液", "last", 140.0, "pct", 2.8)
                ),
                payload -> {
                    pushCalls.incrementAndGet();
                    payloads.add(payload);
                    @SuppressWarnings("unchecked")
                    List<Map<String, Object>> syms = (List<Map<String, Object>>) payload.get("symbols");
                    assertEquals(1, syms.size());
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
        assertEquals(2, pushCalls.get());

        boolean sawEnter = false;
        boolean sawExit = false;
        for (Map<String, Object> payload : payloads) {
            @SuppressWarnings("unchecked")
            List<Map<String, Object>> syms = (List<Map<String, Object>>) payload.get("symbols");
            if ("radar_enter".equals(payload.get("event_type"))) {
                sawEnter = true;
                assertEquals("000858", syms.get(0).get("symbol"));
            } else if ("radar_exit".equals(payload.get("event_type"))) {
                sawExit = true;
                assertEquals("000001", syms.get(0).get("symbol"));
            }
        }
        assertTrue(sawEnter, "entered symbol should be pushed as radar_enter");
        assertTrue(sawExit, "exited symbol should be pushed as radar_exit");

        ArgumentCaptor<RadarTriggerLog> cap = ArgumentCaptor.forClass(RadarTriggerLog.class);
        verify(mapper, times(2)).insertLog(cap.capture());
        assertEquals(2, cap.getAllValues().size());
        for (RadarTriggerLog l : cap.getAllValues()) {
            assertEquals(1, l.getDelivered());
            assertEquals(1, l.getHitCount());
        }
        assertTrue(cap.getAllValues().stream().anyMatch(l -> "radar_exit".equals(l.getEventType())));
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



    @Test
    void firstScanOnlyPersistsBaselineWithoutPushing() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        AtomicInteger pushCalls = new AtomicInteger();
        StrategyRadarService svc = new StrategyRadarService(
                mapper, null,
                (mkt, cond, filters, sort, lim) -> List.of(
                        Map.of("symbol", "600519", "last", 1500.0, "pct", 3.5),
                        Map.of("symbol", "000858", "last", 140.0, "pct", 2.8)),
                payload -> {
                    pushCalls.incrementAndGet();
                    return Map.of("code", 0);
                }, false);
        StrategyRadar r = sampleRadar(null);
        StrategyRadarService.RunOutcome out = svc.evaluate(r, false);
        assertEquals(2, out.hitCount());
        assertEquals(0, out.enteredCount());
        assertFalse(out.pushed());
        assertEquals(0, pushCalls.get());
        verify(mapper).updateRunState(eq(r.getId()), eq(2), contains("600519"));
        verify(mapper, never()).insertLog(any());
    }

    @Test
    void cooldownSkipsSymbolStillInCooldownWindow() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        when(mapper.recentCooldownCount(eq("01900000-0000-7000-8000-000000000010"), eq("[{\"symbol\":\"600519\"}]"), eq(60)))
                .thenReturn(1);
        AtomicInteger pushCalls = new AtomicInteger();
        StrategyRadarService svc = new StrategyRadarService(
                mapper, null,
                (mkt, cond, filters, sort, lim) -> List.of(Map.of("symbol", "600519", "last", 1500.0, "pct", 3.5)),
                payload -> {
                    pushCalls.incrementAndGet();
                    return Map.of("code", 0);
                }, false);
        StrategyRadar r = sampleRadar("[]");
        r.setCooldownSec(60);
        StrategyRadarService.RunOutcome out = svc.evaluate(r, false);
        assertFalse(out.pushed());
        assertEquals(0, pushCalls.get());
        verify(mapper).recentCooldownCount("01900000-0000-7000-8000-000000000010",
                "[{\"symbol\":\"600519\"}]", 60);
        verify(mapper, never()).insertLog(any());
    }

    @Test
    void cooldownQueryUsesObjectArraySchemaAndRadarEnterEvent() throws Exception {
        Select sel = StrategyRadarMapper.class
                .getMethod("recentCooldownCount", String.class, String.class, int.class)
                .getAnnotation(Select.class);
        String sql = String.join(" ", sel.value());
        assertTrue(sql.contains("event_type = 'radar_enter'"), sql);
        assertTrue(sql.contains("symbols_json @> CAST(#{symbolJson} AS jsonb)"), sql);

        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        StrategyRadarService svc = new StrategyRadarService(
                mapper, null,
                (mkt, cond, filters, sort, lim) -> List.of(Map.of("symbol", "600519", "last", 1500.0, "pct", 3.5)),
                payload -> Map.of("code", 0), false);
        StrategyRadar r = sampleRadar("[]");
        r.setCooldownSec(60);
        svc.evaluate(r, false);
        ArgumentCaptor<String> jsonCap = ArgumentCaptor.forClass(String.class);
        verify(mapper).recentCooldownCount(eq("01900000-0000-7000-8000-000000000010"), jsonCap.capture(), eq(60));
        assertEquals("[{\"symbol\":\"600519\"}]", jsonCap.getValue());
    }

    @Test
    void explicitBoundEndpointsAllDisabledLogsErrorInsteadOfFallbackChannel() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        WebhookEndpointService epSvc = mock(WebhookEndpointService.class);
        when(epSvc.resolveOwnedEnabled(anyString(), anyList())).thenReturn(List.of());
        AtomicInteger pushCalls = new AtomicInteger();
        StrategyRadarService svc = new StrategyRadarService(
                mapper, epSvc,
                (mkt, cond, filters, sort, lim) -> List.of(Map.of("symbol", "600519", "last", 1500.0, "pct", 3.5)),
                payload -> {
                    pushCalls.incrementAndGet();
                    return Map.of("code", 0);
                }, false);
        StrategyRadar r = sampleRadar("[]");
        r.setEndpointIdsJson("[\"01900000-0000-7000-8000-000000000001\"]");
        StrategyRadarService.RunOutcome out = svc.evaluate(r, false);
        assertTrue(out.pushed());
        assertFalse(out.delivered());
        assertEquals("bound endpoints disabled or deleted", out.errorMsg());
        assertEquals(0, pushCalls.get());
        verify(mapper).insertLog(argThat(l -> l.getDelivered() == 0
                && "bound endpoints disabled or deleted".equals(l.getErrorMsg())
                && "radar_enter".equals(l.getEventType())));
    }

    @Test
    void perRadarLockAcquiredAndReleasedAroundEvaluate() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        RedisSchedulerLock lock = mock(RedisSchedulerLock.class);
        when(lock.tryAcquire(eq("lock:radar:01900000-0000-7000-8000-000000000010"), any())).thenReturn(true);
        StrategyRadarService svc = new StrategyRadarService(
                mapper, null,
                (mkt, cond, filters, sort, lim) -> List.of(Map.of("symbol", "600519", "last", 1500.0, "pct", 3.5)),
                payload -> Map.of("code", 0), false, lock);
        StrategyRadar r = sampleRadar("[\"600519\"]");
        svc.evaluate(r, false);
        verify(lock).tryAcquire(eq("lock:radar:" + r.getId()), eq(java.time.Duration.ofSeconds(60)));
        verify(lock).release("lock:radar:" + r.getId());
    }

    @Test
    void lockBusySkipsEvaluateWithoutUpdatingState() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        RedisSchedulerLock lock = mock(RedisSchedulerLock.class);
        when(lock.tryAcquire(anyString(), any())).thenReturn(false);
        AtomicInteger pushCalls = new AtomicInteger();
        StrategyRadarService svc = new StrategyRadarService(
                mapper, null,
                (mkt, cond, filters, sort, lim) -> List.of(Map.of("symbol", "600519", "last", 1500.0, "pct", 3.5)),
                payload -> {
                    pushCalls.incrementAndGet();
                    return Map.of("code", 0);
                }, false, lock);
        StrategyRadarService.RunOutcome out = svc.evaluate(sampleRadar("[\"600519\"]"), false);
        assertEquals("radar lock busy", out.errorMsg());
        assertEquals(0, pushCalls.get());
        verify(lock, never()).release(anyString());
        verify(mapper, never()).updateRunState(anyString(), anyInt(), anyString());
    }

    @Test
    void createRejectsEndpointIdsNotOwnedOrDisabled() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        WebhookEndpointService epSvc = mock(WebhookEndpointService.class);
        when(mapper.countByUser("u-1")).thenReturn(0);
        when(epSvc.resolveOwnedEnabled(eq("u-1"), eq(List.of("ep-foreign")))).thenReturn(List.of());
        StrategyRadarService svc = new StrategyRadarService(mapper, epSvc,
                (mkt, cond, filters, sort, lim) -> List.of(), payload -> Map.of(), false);
        assertThrows(RuleService.BadRequestException.class, () ->
                svc.create("u-1", "radar", "A_SHARE", "{}", null, null, 60,
                        "webhook", List.of("ep-foreign"), false, 300));
        verify(mapper, never()).insert(any());
    }

    @Test
    void multiMarketTradingHoursUseLocalExchangeTime() {
        ZoneId sh = ZoneId.of("Asia/Shanghai");
        ZoneId ny = ZoneId.of("America/New_York");
        // 周二 10:30 CST = 周一 21:30 NY：A 股/港股开市，美股休市
        ZonedDateTime t = ZonedDateTime.of(2026, 12, 15, 10, 30, 0, 0, sh);
        assertTrue(StrategyRadarService.isTradingHours("A_SHARE", t));
        assertTrue(StrategyRadarService.isTradingHours("HK", t));
        assertFalse(StrategyRadarService.isTradingHours("US", t));
        // 周二 10:30 NY 开市
        assertTrue(StrategyRadarService.isTradingHours("US", ZonedDateTime.of(2026, 12, 15, 10, 30, 0, 0, ny)));
        // 周六任何市场仅 CRYPTO 开市
        ZonedDateTime sat = ZonedDateTime.of(2026, 12, 19, 10, 30, 0, 0, sh);
        assertFalse(StrategyRadarService.isTradingHours("A_SHARE", sat));
        assertFalse(StrategyRadarService.isTradingHours("HK", sat));
        assertFalse(StrategyRadarService.isTradingHours("US", sat));
        assertTrue(StrategyRadarService.isTradingHours("CRYPTO", sat));
    }

    @Test
    void listDueActiveFiltersClosedMarketsInSqlToPreventStarvation() throws Exception {
        Select sel = StrategyRadarMapper.class
                .getMethod("listDueActive", int.class).getAnnotation(Select.class);
        String sql = String.join(" ", sel.value());
        assertTrue(sql.contains("trading_hours_only = 0 OR market = 'CRYPTO'"), sql);
        assertTrue(sql.contains("market = 'A_SHARE'") && sql.contains("Asia/Shanghai"), sql);
        assertTrue(sql.contains("market = 'HK'") && sql.contains("Asia/Hong_Kong"), sql);
        assertTrue(sql.contains("market = 'US'") && sql.contains("America/New_York"), sql);
        assertTrue(sql.contains("ORDER BY last_run_at ASC NULLS FIRST, id ASC LIMIT #{limit}"), sql);
    }

    @Test
    void pollDueRadarsSkipsClosedMarketTradingHoursOnlyRadars() {
        String closedMarket = List.of("A_SHARE", "HK", "US").stream()
                .filter(m -> !StrategyRadarService.isTradingHours(m))
                .findFirst().orElseThrow();

        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        StrategyRadar closed = sampleRadar("[]");
        closed.setId("closed-market");
        closed.setMarket(closedMarket);
        closed.setTradingHoursOnly(1);
        StrategyRadar alwaysOn = sampleRadar("[]");
        alwaysOn.setId("always-on");
        alwaysOn.setMarket("CRYPTO");
        alwaysOn.setTradingHoursOnly(1);
        when(mapper.listDueActive(200)).thenReturn(List.of(closed, alwaysOn));
        StrategyRadarService svc = new StrategyRadarService(
                mapper, null,
                (mkt, cond, filters, sort, lim) -> List.of(),
                payload -> Map.of("code", 0), true);

        svc.pollDueRadars();
        verify(mapper, never()).updateRunState(eq("closed-market"), anyInt(), anyString());
        verify(mapper).updateRunState(eq("always-on"), anyInt(), anyString());
        verify(mapper).listDueActive(200);
    }
}
