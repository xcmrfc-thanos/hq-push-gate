package com.hqpush.biz.interfaces.controller;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.StrategyRadarService;
import com.hqpush.biz.application.radar.RadarExecutionService;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.interfaces.dto.RadarDtos;
import org.junit.jupiter.api.Test;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** RadarController 单测：拆分服务委托与 Record DTO 绑定。 */
class RadarControllerTest {

    private final ObjectMapper om = new ObjectMapper();

    @Test
    void delegatesCrudRunNowAndReplayToSplitServices() throws Exception {
        StrategyRadarService radars = mock(StrategyRadarService.class);
        RadarExecutionService exec = mock(RadarExecutionService.class);
        StrategyRadar created = new StrategyRadar();
        created.setId("r-1");
        when(radars.create(eq("u-1"), eq("多头"), eq("A_SHARE"), eq("{\"type\":\"MA_BULL\"}"), isNull(),
                isNull(), eq(60), eq("webhook"), eq(List.of()), eq(true), eq(300))).thenReturn(created);
        when(exec.runNow("u-1", "r-1")).thenReturn(
                new RadarExecutionService.RunOutcome(1, 1, 0, true, true, 200, 10L, null, List.of()));
        when(exec.replayLog("u-1", "r-1", "log-1")).thenReturn(Map.of("delivered", true));

        RadarController c = new RadarController(radars, exec);
        RadarDtos.RadarUpsertRequest req = new RadarDtos.RadarUpsertRequest(
                "多头", "A_SHARE", om.readTree("{\"type\":\"MA_BULL\"}"), null,
                null, 60, "webhook", List.of(), true, 300);
        assertEquals(0, c.create("u-1", req).get("code"));
        assertEquals(0, c.runNow("u-1", "r-1").get("code"));
        assertEquals(0, c.replayLog("u-1", "r-1", "log-1").get("code"));
        verify(exec).runNow("u-1", "r-1");
        verify(exec).replayLog("u-1", "r-1", "log-1");
    }
}
