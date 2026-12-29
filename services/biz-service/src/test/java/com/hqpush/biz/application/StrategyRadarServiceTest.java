package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.QuotaExceededException;
import com.hqpush.biz.application.radar.RadarJson;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.infrastructure.persistence.StrategyRadarMapper;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.InOrder;

import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/**
 * 策略雷达配置管理单测（拆分 1/3）：创建/编辑校验、配额串行化、原生 boolean 与日志分页。
 */
class StrategyRadarServiceTest {

    private StrategyRadarMapper mapper;
    private WebhookEndpointService epSvc;
    private StrategyRadarService svc;

    @BeforeEach
    void setup() {
        mapper = mock(StrategyRadarMapper.class);
        epSvc = mock(WebhookEndpointService.class);
        svc = new StrategyRadarService(mapper, epSvc, new RadarJson(new ObjectMapper()));
    }

    private static StrategyRadar sampleRadar() {
        StrategyRadar r = new StrategyRadar();
        r.setId("01900000-0000-7000-8000-000000000010");
        r.setUserId("01900000-0000-7000-8000-000000000042");
        r.setName("均线多头放量");
        r.setMarket("A_SHARE");
        r.setConditionJson("{\"type\":\"MA_BULL\"}");
        r.setSortBy("pct_desc");
        r.setChannelPrefer("webhook");
        r.setIntervalSec(60);
        r.setTradingHoursOnly(true);
        r.setCooldownSec(300);
        r.setStatus(1);
        return r;
    }

    @Test
    void createValidatesJsonUuidOwnershipAndEnforcesQuotaUnderLock() {
        String foreign = "01900000-0000-7000-8000-000000000099";
        when(epSvc.resolveOwnedEnabled("u-1", List.of(foreign))).thenReturn(List.of());
        assertThrows(BadRequestException.class, () ->
                svc.create("u-1", "radar", "A_SHARE", "{}", null, null, 60, "webhook", List.of(foreign), true, 300));
        assertThrows(BadRequestException.class, () ->
                svc.create("u-1", "radar", "A_SHARE", "not-json", null, null, 60, "webhook", List.of(), true, 300));
        assertThrows(BadRequestException.class, () ->
                svc.create("u-1", "radar", "A_SHARE", "{}", null, null, 60, "webhook", List.of("bad-uuid"), true, 300));

        when(mapper.countByUser("u-1")).thenReturn(20);
        assertThrows(QuotaExceededException.class, () ->
                svc.create("u-1", "radar", "A_SHARE", "{}", null, null, 60, "webhook", List.of(), true, 300));
        InOrder order = inOrder(mapper);
        order.verify(mapper).lockUser("u-1");
        order.verify(mapper).countByUser("u-1");
        verify(mapper, never()).insert(any());
    }

    @Test
    void updateStatusDeleteAndListLogsEnforceOwnershipAndPagination() {
        StrategyRadar existing = sampleRadar();
        when(mapper.findById(existing.getId())).thenReturn(existing);

        StrategyRadar updated = svc.update(existing.getUserId(), existing.getId(),
                "新雷达", null, "{\"type\":\"MA_BULL\"}", null, null, 120, null, List.of(), false, 90);
        assertEquals("新雷达", updated.getName());
        assertEquals(120, updated.getIntervalSec());
        assertFalse(updated.isTradingHoursOnly());
        verify(mapper).update(existing);

        svc.updateStatus(existing.getUserId(), existing.getId(), 0);
        verify(mapper).updateStatus(existing.getId(), existing.getUserId(), 0);

        svc.listLogs(existing.getUserId(), existing.getId(), 500, -5);
        verify(mapper).listLogs(existing.getId(), 200, 0);

        svc.delete(existing.getUserId(), existing.getId());
        verify(mapper).delete(existing.getId(), existing.getUserId());
    }
}
