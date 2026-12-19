package com.hqpush.biz.interfaces;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.StrategyRadarService;
import com.hqpush.biz.domain.StrategyRadar;
import org.springframework.web.bind.annotation.*;

import java.util.Map;

/** 策略雷达（动态选股池 Hook）REST 接口（/api/v1/radars，JWT 用户面；docs/14 P2-3）。 */
@RestController
@RequestMapping("/api/v1/radars")
public class RadarController {

    private static final ObjectMapper OM = new ObjectMapper();

    private final StrategyRadarService radars;
    private final AuthController authHelper;

    public RadarController(StrategyRadarService radars, AuthController authHelper) {
        this.radars = radars;
        this.authHelper = authHelper;
    }

    @GetMapping
    public Map<String, Object> list(@RequestHeader("Authorization") String authorization) {
        String uid = authHelper.currentUid(authorization);
        return ApiResult.ok(radars.list(uid));
    }

    @PostMapping
    public Map<String, Object> create(@RequestHeader("Authorization") String authorization,
                                      @RequestBody Map<String, Object> body) throws Exception {
        String uid = authHelper.currentUid(authorization);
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
                uid, name, market, condJson, filtersJson, sortBy, intervalSec,
                channelPrefer, endpointIds, tradingHoursOnly, cooldownSec);
        return ApiResult.ok(created);
    }

    @PatchMapping("/{id}/status")
    public Map<String, Object> updateStatus(@RequestHeader("Authorization") String authorization,
                                            @PathVariable("id") String id,
                                            @RequestBody Map<String, Integer> body) {
        String uid = authHelper.currentUid(authorization);
        int status = body.getOrDefault("status", 0);
        return ApiResult.ok(radars.updateStatus(uid, id, status));
    }

    @DeleteMapping("/{id}")
    public Map<String, Object> delete(@RequestHeader("Authorization") String authorization,
                                      @PathVariable("id") String id) {
        String uid = authHelper.currentUid(authorization);
        radars.delete(uid, id);
        return ApiResult.ok();
    }

    @PostMapping("/{id}/run")
    public Map<String, Object> runNow(@RequestHeader("Authorization") String authorization,
                                      @PathVariable("id") String id) {
        String uid = authHelper.currentUid(authorization);
        return ApiResult.ok(radars.runNow(uid, id));
    }

    @GetMapping("/{id}/logs")
    public Map<String, Object> logs(@RequestHeader("Authorization") String authorization,
                                    @PathVariable("id") String id) {
        String uid = authHelper.currentUid(authorization);
        return ApiResult.ok(radars.listLogs(uid, id));
    }

    @PostMapping("/{id}/logs/{logId}/replay")
    public Map<String, Object> replayLog(@RequestHeader("Authorization") String authorization,
                                         @PathVariable("id") String id,
                                         @PathVariable("logId") String logId) {
        String uid = authHelper.currentUid(authorization);
        return ApiResult.ok(radars.replayLog(uid, id, logId));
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

    private static String toJsonStr(Object o) throws Exception {
        if (o == null) {
            return null;
        }
        return o instanceof String s ? s : OM.writeValueAsString(o);
    }
}
