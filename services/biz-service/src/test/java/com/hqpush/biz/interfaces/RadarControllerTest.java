package com.hqpush.biz.interfaces;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.StrategyRadarService;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import org.junit.jupiter.api.Test;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestParam;

import java.lang.reflect.Method;
import java.lang.reflect.Parameter;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class RadarControllerTest {

    @Test
    void controllerUsesCurrentUserIdAndContainerObjectMapper() throws Exception {
        StrategyRadarService svc = mock(StrategyRadarService.class);
        RadarController controller = new RadarController(svc, new ObjectMapper());
        when(svc.list("u-1")).thenReturn(List.of());
        controller.list("u-1");
        verify(svc).list("u-1");

        Method list = RadarController.class.getMethod("list", String.class);
        Parameter p = list.getParameters()[0];
        assertNotNull(p.getAnnotation(CurrentUserId.class));
    }

    @Test
    void putUpdateEndpointDelegatesParsedBody() throws Exception {
        StrategyRadarService svc = mock(StrategyRadarService.class);
        StrategyRadar updated = new StrategyRadar();
        updated.setId("01900000-0000-7000-8000-000000000010");
        updated.setName("new");
        when(svc.update(anyString(), anyString(), any(), any(), any(), any(), any(),
                any(), any(), any(), any(), any())).thenReturn(updated);
        RadarController controller = new RadarController(svc, new ObjectMapper());
        Map<String, Object> body = Map.of(
                "name", "new",
                "market", "HK",
                "condition", Map.of("type", "MA_BULL"),
                "filters", Map.of("min", 1),
                "intervalSec", 120,
                "channelPrefer", "feishu",
                "endpointIds", List.of("01900000-0000-7000-8000-000000000001"),
                "tradingHoursOnly", true,
                "cooldownSec", 90);
        Map<String, Object> resp = controller.update("u-1", updated.getId(), body);
        assertEquals(0, resp.get("code"));
        verify(svc).update(eq("u-1"), eq(updated.getId()), eq("new"), eq("HK"),
                eq("{\"type\":\"MA_BULL\"}"), eq("{\"min\":1}"), isNull(), eq(120),
                eq("feishu"), eq(List.of("01900000-0000-7000-8000-000000000001")),
                eq(Boolean.TRUE), eq(90));

        Method update = RadarController.class.getMethod("update", String.class, String.class, Map.class);
        assertNotNull(update.getAnnotation(PutMapping.class));
    }

    @Test
    void logsPassesPaginationParams() {
        StrategyRadarService svc = mock(StrategyRadarService.class);
        RadarController controller = new RadarController(svc, new ObjectMapper());
        when(svc.listLogs("u-1", "r-1", 20, 40)).thenReturn(List.of(new RadarTriggerLog()));
        controller.logs("u-1", "r-1", 20, 40);
        verify(svc).listLogs("u-1", "r-1", 20, 40);

        Method logs = RadarController.class.getMethods()[0];
        for (Method m : RadarController.class.getMethods()) {
            if (m.getName().equals("logs")) {
                logs = m;
            }
        }
        Parameter[] params = logs.getParameters();
        assertNotNull(params[2].getAnnotation(RequestParam.class));
        assertNotNull(params[3].getAnnotation(RequestParam.class));
    }
}
