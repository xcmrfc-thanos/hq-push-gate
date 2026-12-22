package com.hqpush.biz.application.radar;

import com.hqpush.biz.application.WebhookEndpointService;
import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.StrategyRadarMapper;
import com.hqpush.biz.domain.WebhookEndpoint;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class RadarDispatcherTest {

    private static StrategyRadar radar() {
        StrategyRadar r = new StrategyRadar();
        r.setId("01900000-0000-7000-8000-000000000010");
        r.setUserId("01900000-0000-7000-8000-000000000042");
        r.setName("radar");
        r.setMarket("A_SHARE");
        r.setChannelPrefer("webhook");
        return r;
    }

    @Test
    void allTargetsFailingReportsNotDeliveredAndLogsFailure() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        RadarDispatcher dispatcher = new RadarDispatcher(mapper, null,
                payload -> Map.of("code", 50312, "msg", "down"));
        RadarDispatcher.DispatchSummary out = dispatcher.dispatchGroup(
                radar(), List.of(Map.of("symbol", "600519")), "radar_enter", true);
        assertTrue(out.pushed());
        assertFalse(out.delivered());
        assertEquals("down", out.errorMsg());
        verify(mapper).insertLog(argThat(l -> l.getDelivered() == 0
                && "radar_enter".equals(l.getEventType())));
    }

    @Test
    void explicitBoundDisabledLogsErrorWithoutFallbackPush() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        WebhookEndpointService epSvc = mock(WebhookEndpointService.class);
        when(epSvc.resolveOwnedEnabled(anyString(), anyList())).thenReturn(List.of());
        RadarDispatcher dispatcher = new RadarDispatcher(mapper, epSvc,
                payload -> {
                    fail("should not push fallback channel when explicit endpoints are bound");
                    return Map.of();
                });
        StrategyRadar r = radar();
        r.setEndpointIdsJson("[\"01900000-0000-7000-8000-000000000001\"]");
        RadarDispatcher.DispatchSummary out = dispatcher.dispatchGroup(
                r, List.of(Map.of("symbol", "600519")), "radar_enter", false);
        assertTrue(out.pushed());
        assertFalse(out.delivered());
        assertEquals("bound endpoints disabled or deleted", out.errorMsg());
        ArgumentCaptor<RadarTriggerLog> cap = ArgumentCaptor.forClass(RadarTriggerLog.class);
        verify(mapper).insertLog(cap.capture());
        assertEquals(0, cap.getValue().getDelivered());
    }

    @Test
    void fansOutToMultipleEndpointsWithEventTypeAndEndpointFields() {
        StrategyRadarMapper mapper = mock(StrategyRadarMapper.class);
        WebhookEndpointService epSvc = mock(WebhookEndpointService.class);
        WebhookEndpoint ep = new WebhookEndpoint();
        ep.setId("01900000-0000-7000-8000-000000000001");
        ep.setName("飞书");
        ep.setEndpointType("feishu");
        ep.setUrl("https://open.feishu.cn/hook/a");
        ep.setEnabled(1);
        when(epSvc.resolveOwnedEnabled(anyString(), anyList())).thenReturn(List.of(ep));
        when(epSvc.decryptSecret(any())).thenReturn("sk");
        final java.util.List<Map<String, Object>> payloads = new java.util.ArrayList<>();
        RadarDispatcher dispatcher = new RadarDispatcher(mapper, epSvc, payload -> {
            payloads.add(payload);
            return Map.of("code", 0, "data", Map.of("delivered", true, "status_code", 200, "latency_ms", 12));
        });
        StrategyRadar r = radar();
        r.setEndpointIdsJson("[\"01900000-0000-7000-8000-000000000001\"]");
        RadarDispatcher.DispatchSummary out = dispatcher.dispatchGroup(
                r, List.of(Map.of("symbol", "600519")), "radar_exit", true);
        assertTrue(out.delivered());
        assertEquals(1, payloads.size());
        assertEquals("radar_exit", payloads.get(0).get("event_type"));
        assertEquals("sk", payloads.get(0).get("target_secret"));
        verify(mapper).insertLog(argThat(l -> l.getDelivered() == 1
                && "radar_exit".equals(l.getEventType())
                && "01900000-0000-7000-8000-000000000001".equals(l.getEndpointId())));
    }
}
