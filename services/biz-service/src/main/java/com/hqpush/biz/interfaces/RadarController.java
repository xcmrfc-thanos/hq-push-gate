package com.hqpush.biz.interfaces;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.StrategyRadarService;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.domain.StrategyRadar;
import org.springframework.web.bind.annotation.*;

import java.util.Map;

/** 策略雷达（动态选股池 Hook）REST 接口（/api/v1/radars，JWT 用户面；docs/14 P2-3）。 */
@RestController
@RequestMapping("/api/v1/radars")
public class RadarController {

    private final StrategyRadarService radars;
    private final ObjectMapper om;

    public RadarController(StrategyRadarService radars, ObjectMapper om) {
        this.radars = radars;
        this.om = om;
    }

    @GetMapping
    public Map<String, Object> list(@CurrentUserId String userId) {
        return ApiResult.ok(radars.list(userId));
    }

    @PostMapping
    public Map<String, Object> create(@CurrentUserId String userId,
                                      @RequestBody Map<String, Object> body) throws Exception {
        String name = asStr(body.get("name"));
        String market = asStr(body.get("market"));
        String condJson = toJsonStr(body.get("condition"));
        String filtersJson = body.get("filters") == null ? null : toJsonStr(body.get("filters"));
        String sortBy = asStr(body.get("sortBy"));
        Integer intervalSec = asInt(body.get("intervalSec"));
        String channelPrefer = asStr(body.get("channelPrefer"));
        Integer cooldownSec = asInt(body.get("cooldownSec"));
        boolean tradingHoursOnly = Boolean.TRUE.equals(body.get("tradingHoursOnly"));
        java.util.List<String> endpointIds = asStringList(body.get("endpointIds"));
        StrategyRadar created = radars.create(
                userId, name, market, condJson, filtersJson, sortBy, intervalSec,
                channelPrefer, endpointIds, tradingHoursOnly, cooldownSec);
        return ApiResult.ok(created);
    }

    @PutMapping("/{id}")
    public Map<String, Object> update(@CurrentUserId String userId,
                                      @PathVariable("id") String id,
                                      @RequestBody Map<String, Object> body) throws Exception {
        String name = asStr(body.get("name"));
        String market = asStr(body.get("market"));
        String condJson = body.containsKey("condition") ? toJsonStr(body.get("condition")) : null;
        String filtersJson = body.containsKey("filters")
                ? (body.get("filters") == null ? null : toJsonStr(body.get("filters"))) : null;
        String sortBy = asStr(body.get("sortBy"));
        Integer intervalSec = asInt(body.get("intervalSec"));
        String channelPrefer = asStr(body.get("channelPrefer"));
        Integer cooldownSec = asInt(body.get("cooldownSec"));
        Boolean tradingHoursOnly = body.containsKey("tradingHoursOnly")
                ? Boolean.TRUE.equals(body.get("tradingHoursOnly")) : null;
        java.util.List<String> endpointIds = body.containsKey("endpointIds")
                ? asStringList(body.get("endpointIds")) : null;
        StrategyRadar updated = radars.update(
                userId, id, name, market, condJson, filtersJson, sortBy, intervalSec,
                channelPrefer, endpointIds, tradingHoursOnly, cooldownSec);
        return ApiResult.ok(updated);
    }

    @PatchMapping("/{id}/status")
    public Map<String, Object> updateStatus(@CurrentUserId String userId,
                                            @PathVariable("id") String id,
                                            @RequestBody Map<String, Integer> body) {
        int status = body.getOrDefault("status", 0);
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
        return ApiResult.ok(radars.runNow(userId, id));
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
        return ApiResult.ok(radars.replayLog(userId, id, logId));
    }

    private static java.util.List<String> asStringList(Object o) {
        if (!(o instanceof java.util.List<?> list)) {
            return java.util.List.of();
        }
        java.util.List<String> out = new java.util.ArrayList<>();
        for (Object item : list) {
            if (item != null) {
                out.add(String.valueOf(item));
            }
        }
        return out;
    }

    private static String asStr(Object o) {
        return o == null ? null : String.valueOf(o);
    }

    private static Integer asInt(Object o) {
        return o instanceof Number n ? n.intValue() : null;
    }

    private String toJsonStr(Object o) throws Exception {
        if (o == null) {
            return null;
        }
        return o instanceof String s ? s : om.writeValueAsString(o);
    }
}
