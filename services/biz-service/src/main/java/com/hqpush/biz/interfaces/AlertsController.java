package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AlertProxyService;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.config.CurrentUserId;
import org.springframework.web.bind.annotation.*;

import java.util.Map;

/** 告警补拉（GET /api/v1/alerts?cursor=&limit=）与 ACK（docs/04 §6）。 */
@RestController
@RequestMapping("/api/v1/alerts")
public class AlertsController {

    private final AlertProxyService alerts;

    public AlertsController(AlertProxyService alerts) {
        this.alerts = alerts;
    }

    @GetMapping
    public Map<String, Object> pull(@CurrentUserId String uid,
                                    @RequestParam(defaultValue = "0") long cursor,
                                    @RequestParam(defaultValue = "50") int limit) {
        return alerts.pull(uid, cursor, limit);
    }

    @PostMapping("/ack")
    public Map<String, Object> ack(@CurrentUserId String uid,
                                   @RequestBody Map<String, String> body) {
        boolean updated = alerts.ack(uid, body.get("delivery_id"));
        return ApiResult.ok(Map.of("updated", updated));
    }
}
