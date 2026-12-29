package com.hqpush.biz.interfaces.controller;

import com.fasterxml.jackson.databind.JsonNode;
import com.hqpush.biz.application.StrategyRadarService;
import com.hqpush.biz.application.radar.RadarExecutionService;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.interfaces.dto.ApiResult;
import com.hqpush.biz.interfaces.dto.RadarDtos;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PatchMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

import java.util.Map;

/**
 * 策略雷达配置、立即执行与触发日志重放接口（{@code /api/v1/radars}）。
 */
@RestController
@RequestMapping("/api/v1/radars")
public class RadarController {

    private final StrategyRadarService radars;
    private final RadarExecutionService executionService;

    public RadarController(StrategyRadarService radars, RadarExecutionService executionService) {
        this.radars = radars;
        this.executionService = executionService;
    }

    @GetMapping
    public Map<String, Object> list(@CurrentUserId String userId) {
        return ApiResult.ok(radars.list(userId));
    }

    @PostMapping
    public Map<String, Object> create(@CurrentUserId String userId,
                                      @RequestBody RadarDtos.RadarUpsertRequest body) {
        StrategyRadar created = radars.create(
                userId,
                body.name(),
                body.market(),
                jsonNodeToString(body.condition()),
                jsonNodeToString(body.filters()),
                body.sortBy(),
                body.intervalSec(),
                body.channelPrefer(),
                body.endpointIds(),
                Boolean.TRUE.equals(body.tradingHoursOnly()),
                body.cooldownSec());
        return ApiResult.ok(created);
    }

    @PutMapping("/{id}")
    public Map<String, Object> update(@CurrentUserId String userId,
                                      @PathVariable("id") String id,
                                      @RequestBody RadarDtos.RadarUpsertRequest body) {
        StrategyRadar updated = radars.update(
                userId,
                id,
                body.name(),
                body.market(),
                jsonNodeToString(body.condition()),
                jsonNodeToString(body.filters()),
                body.sortBy(),
                body.intervalSec(),
                body.channelPrefer(),
                body.endpointIds(),
                body.tradingHoursOnly(),
                body.cooldownSec());
        return ApiResult.ok(updated);
    }

    @PatchMapping("/{id}/status")
    public Map<String, Object> updateStatus(@CurrentUserId String userId,
                                            @PathVariable("id") String id,
                                            @RequestBody RadarDtos.RadarStatusRequest body) {
        int status = (body == null || body.status() == null) ? 0 : body.status();
        return ApiResult.ok(radars.updateStatus(userId, id, status));
    }

    @DeleteMapping("/{id}")
    public Map<String, Object> delete(@CurrentUserId String userId,
                                      @PathVariable("id") String id) {
        radars.delete(userId, id);
        return ApiResult.ok();
    }

    @PostMapping("/{id}/run")
    public Map<String, Object> runNow(@CurrentUserId String userId,
                                      @PathVariable("id") String id) {
        return ApiResult.ok(executionService.runNow(userId, id));
    }

    @GetMapping("/{id}/logs")
    public Map<String, Object> logs(@CurrentUserId String userId,
                                    @PathVariable("id") String id,
                                    @RequestParam(value = "limit", defaultValue = "50") int limit,
                                    @RequestParam(value = "offset", defaultValue = "0") int offset) {
        return ApiResult.ok(radars.listLogs(userId, id, limit, offset));
    }

    @PostMapping("/{id}/logs/{logId}/replay")
    public Map<String, Object> replayLog(@CurrentUserId String userId,
                                         @PathVariable("id") String id,
                                         @PathVariable("logId") String logId) {
        return ApiResult.ok(executionService.replayLog(userId, id, logId));
    }

    private static String jsonNodeToString(JsonNode node) {
        if (node == null || node.isNull() || node.isMissingNode()) {
            return null;
        }
        return node.isTextual() ? node.asText() : node.toString();
    }
}
