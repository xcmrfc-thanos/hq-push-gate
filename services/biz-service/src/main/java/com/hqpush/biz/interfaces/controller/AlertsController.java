package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.infrastructure.client.AlertProxyService;
import com.hqpush.biz.interfaces.dto.ApiResult;
import com.hqpush.biz.interfaces.dto.AuthDtos;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

import java.util.Map;

/**
 * 告警收件箱游标补拉与回执确认接口（{@code /api/v1/alerts}）。
 */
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
                                   @RequestBody AuthDtos.AlertAckRequest body) {
        boolean updated = alerts.ack(uid, body == null ? null : body.deliveryId());
        return ApiResult.ok(Map.of("updated", updated));
    }
}
