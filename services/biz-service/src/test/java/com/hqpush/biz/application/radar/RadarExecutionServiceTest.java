package com.hqpush.biz.application.radar;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.StrategyRadarService;
import com.hqpush.biz.application.WebhookEndpointService;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.RateLimitExceededException;
import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.infrastructure.persistence.StrategyRadarMapper;
import com.hqpush.biz.infrastructure.redis.RadarCooldownStore;
import com.hqpush.biz.infrastructure.redis.RateLimiter;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/**
 * 策略雷达执行引擎单测：差集推送、基线建立、5s 选股去重缓存、单次端点加载、runNow 绕过冷却与 replayLog 拒绝禁用端点。
 */
class RadarExecutionServiceTest {

    private final RadarJson radarJson = new RadarJson(new ObjectMapper());

    private static StrategyRadar sampleRadar(String lastHitsJson) {
        StrategyRadar r = new StrategyRadar();
        r.setId("01900000-0000-7000-8000-000000000010");
        r.setUserId("01900000-0000-7000-8000-000000000042");
        r.setName("均线多头");
        r.setMarket("A_SHARE");
        r.setConditionJson("{\"type\":\"MA_BULL\"}");
        r.setSortBy("pct_desc");
        r.setChannelPrefer("webhook");
        r.setIntervalSec(60);
        r.setCooldownSec(300);
        r.setStatus(1);
        r.setLastHitsJson(lastHitsJson);
        return r;
    }

    private RadarExecutionService buildService(StrategyRadarMapper mapper,
                                               WebhookEndpointService epSvc,
                                               RadarExecutionService.ScreenClient screen,
                                               RadarDispatcher.HookPusher pusher,
                                               RadarCooldownStore cooldowns,
                                               RateLimiter rateLimiter) {
        StrategyRadarService radarSvc = new StrategyRadarService(mapper, epSvc, radarJson);
        RadarDispatcher dispatcher = new RadarDispatcher(mapper, epSvc, pusher, radarJson, Clock.systemUTC());
        return new RadarExecutionService(mapper, radarSvc, epSvc, screen, cooldowns, dispatcher, radarJson, rateLimiter);
    }

    @Test
    void evaluatePushesEnterAndExitDiffLoadsEndpointsOnceAndPersistsHits() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        WebhookEndpointService epSvc = mock(WebhookEndpointService.class);
        WebhookEndpoint ep = new WebhookEndpoint();
        ep.setId("ep-1");
        ep.setName("飞书");
        ep.setEndpointType("feishu");
        ep.setUrl("https://open.feishu.cn/hook/a");
        ep.setEnabled(true);
        ep.setHealthStatus("healthy");
        when(epSvc.resolveOwnedEnabled(anyString(), eq(List.of("ep-1")))).thenReturn(List.of(ep));
        when(epSvc.decryptSecret(any())).thenReturn("");

        RadarCooldownStore cooldowns = new RadarCooldownStore(mapper, null);
        List<Map<String, Object>> payloads = new ArrayList<>();
        RadarExecutionService svc = buildService(mapper, epSvc,
                (mkt, cond, filters, sort, lim) -> List.of(
                        Map.of("symbol", "600519", "last", 1500.0, "pct", 3.5),
                        Map.of("symbol", "000858", "last", 140.0, "pct", 2.8)),
                payload -> {
                    payloads.add(payload);
                    return Map.of("code", 0, "data", Map.of("delivered", true, "status_code", 200, "latency_ms", 20));
                },
                cooldowns, mock(RateLimiter.class));

        StrategyRadar radar = sampleRadar("[\"600519\",\"000001\"]");
        radar.setEndpointIdsJson("[\"ep-1\"]");
        RadarExecutionService.RunOutcome out = svc.evaluate(radar, false);
        assertEquals(2, out.hitCount());
        assertEquals(1, out.enteredCount());
        assertEquals(1, out.exitedCount());
        assertTrue(out.delivered());
        assertEquals(2, payloads.size());
        verify(epSvc, times(1)).resolveOwnedEnabled(radar.getUserId(), List.of("ep-1"));
        verify(mapper, times(2)).insertLog(argThat(RadarTriggerLog::isDelivered));
        verify(mapper).updateRunState(eq("01900000-0000-7000-8000-000000000010"), eq(2), contains("000858"));
    }

    @Test
    void evaluateDeduplicatesIdenticalScreenCallsWithinShortCacheWindow() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        RadarCooldownStore cooldowns = new RadarCooldownStore(mapper, null);
        AtomicInteger screenCalls = new AtomicInteger();
        RadarExecutionService svc = buildService(mapper, null,
                (mkt, cond, filters, sort, lim) -> {
                    screenCalls.incrementAndGet();
                    return List.of(Map.of("symbol", "600519"));
                },
                payload -> Map.of("code", 0, "data", Map.of("delivered", true, "status_code", 200)),
                cooldowns, mock(RateLimiter.class));

        StrategyRadar r1 = sampleRadar("[\"600519\"]");
        StrategyRadar r2 = sampleRadar("[\"600519\"]");
        r2.setId("01900000-0000-7000-8000-000000000011");

        svc.evaluate(r1, false);
        svc.evaluate(r2, false);
        assertEquals(1, screenCalls.get(), "identical (market, condition, filters, sortBy) within 5s must hit cache");

        // forceNotify=true（手动 runNow）绕过短缓存拉取最新结果
        svc.evaluate(r1, true);
        assertEquals(2, screenCalls.get());
    }

    @Test
    void firstScanBuildsBaselineAndAllFailuresKeepPreviousHits() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        RadarCooldownStore cooldowns = new RadarCooldownStore(mapper, null);
        RadarExecutionService svc = buildService(mapper, null,
                (mkt, cond, filters, sort, lim) -> List.of(Map.of("symbol", "600519")),
                payload -> Map.of("code", 50312, "msg", "down"),
                cooldowns, mock(RateLimiter.class));

        RadarExecutionService.RunOutcome baseline = svc.evaluate(sampleRadar(null), false);
        assertFalse(baseline.pushed());
        verify(mapper).updateRunState(anyString(), eq(1), contains("600519"));

        RadarExecutionService.RunOutcome fail = svc.evaluate(sampleRadar("[\"000001\"]"), false);
        assertTrue(fail.pushed());
        assertFalse(fail.delivered());
        verify(mapper).updateRunStateKeepHits(anyString(), eq(1));
    }

    @Test
    void runNowRateLimitsAndBypassesCooldown() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        StrategyRadar r = sampleRadar("[\"600519\"]");
        when(mapper.findById(r.getId())).thenReturn(r);
        RadarCooldownStore cooldowns = mock(RadarCooldownStore.class);
        RateLimiter rl = mock(RateLimiter.class);
        AtomicInteger pushCalls = new AtomicInteger();

        RadarExecutionService svc = buildService(mapper, null,
                (mkt, cond, filters, sort, lim) -> List.of(Map.of("symbol", "600519", "last", 1500.0)),
                payload -> {
                    pushCalls.incrementAndGet();
                    return Map.of("code", 0, "data", Map.of("delivered", true, "status_code", 200));
                },
                cooldowns, rl);

        RadarExecutionService.RunOutcome out = svc.runNow(r.getUserId(), r.getId());
        assertTrue(out.pushed());
        assertTrue(out.delivered());
        assertEquals(1, pushCalls.get());
        verify(rl).checkAccountAction(r.getUserId());
        verify(cooldowns, never()).filter(any(), anyList(), anyString());

        doThrow(new RateLimitExceededException(30)).when(rl).checkAccountAction(r.getUserId());
        assertThrows(RateLimitExceededException.class, () -> svc.runNow(r.getUserId(), r.getId()));
    }

    @Test
    void replayLogRateLimitsAndRejectsDisabledEndpoint() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        WebhookEndpointService epSvc = mock(WebhookEndpointService.class);
        RateLimiter rl = mock(RateLimiter.class);
        StrategyRadar r = sampleRadar("[]");
        when(mapper.findById(r.getId())).thenReturn(r);

        RadarTriggerLog logRow = new RadarTriggerLog();
        logRow.setId("log-1");
        logRow.setRadarId(r.getId());
        logRow.setUserId(r.getUserId());
        logRow.setEndpointId("ep-disabled");
        logRow.setChannel("webhook");
        logRow.setEventType("radar_enter");
        logRow.setSymbolsJson("[{\"symbol\":\"600519\"}]");
        when(mapper.findLogById("log-1")).thenReturn(logRow);

        WebhookEndpoint disabled = new WebhookEndpoint();
        disabled.setId("ep-disabled");
        disabled.setEnabled(false);
        when(epSvc.getOwned(r.getUserId(), "ep-disabled")).thenReturn(disabled);

        RadarExecutionService svc = buildService(mapper, epSvc,
                (mkt, cond, filters, sort, lim) -> List.of(),
                payload -> {
                    fail("must not push to disabled endpoint");
                    return Map.of();
                },
                mock(RadarCooldownStore.class), rl);

        assertThrows(BadRequestException.class, () -> svc.replayLog(r.getUserId(), r.getId(), "log-1"));
        verify(rl).checkAccountAction(r.getUserId());
    }
}
