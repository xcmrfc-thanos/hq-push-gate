package com.hqpush.biz.interfaces.controller;

import com.fasterxml.jackson.databind.JsonNode;
import com.hqpush.biz.application.SubscribeService;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.interfaces.dto.ApiResult;
import com.hqpush.biz.interfaces.dto.RuleDtos;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

import java.util.Map;

/**
 * 订阅管理接口（{@code /api/v1/alarm/subscribe}，统一使用规范结构化条件字段）。
 */
@RestController
@RequestMapping("/api/v1/alarm/subscribe")
public class SubscribeController {

    private final SubscribeService subscribe;

    public SubscribeController(SubscribeService subscribe) {
        this.subscribe = subscribe;
    }

    @PostMapping
    public Map<String, Object> create(@CurrentUserId String userId,
                                      @RequestBody RuleDtos.SubscribeRequest body) {
        if (body == null || body.symbol() == null || body.ruleType() == null || body.condition() == null) {
            throw new BadRequestException("symbol, ruleType and condition required");
        }
        JsonNode cond = body.condition();
        String condJson = cond.isTextual() ? cond.asText() : cond.toString();
        AlertRule r = subscribe.subscribe(
                userId,
                body.market(),
                body.symbol(),
                body.ruleType(),
                condJson,
                body.cooldownSec(),
                body.channelPrefer(),
                body.endpointIds());
        return ApiResult.ok(Map.of(
                "subscribeId", r.getId(),
                "subscribeKey", r.getSubscribeKey(),
                "symbol", r.getSymbol(),
                "ruleType", r.getRuleType(),
                "channelPrefer", r.getChannelPrefer() == null ? "email" : r.getChannelPrefer()));
    }

    @DeleteMapping
    public Map<String, Object> delete(@CurrentUserId String userId,
                                      @RequestParam String subscribeKey) {
        subscribe.unsubscribeByKey(userId, subscribeKey);
        return ApiResult.ok();
    }

    @GetMapping
    public Map<String, Object> list(@CurrentUserId String userId) {
        return ApiResult.ok(subscribe.listApi(userId));
    }
}
