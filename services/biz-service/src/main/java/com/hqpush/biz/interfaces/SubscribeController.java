package com.hqpush.biz.interfaces;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.SubscribeService;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.domain.AlertRule;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.*;

import java.util.List;
import java.util.Map;

/**
 * 订阅糖衣接口（/api/v1/alarm/subscribe，docs/10 §3.2/§7：外部设计映射到 alert_rule）。
 * 配额（api_max_sub）与免费套餐短信拦截在 SubscribeService 后端事务内强制。
 */
@RestController
@RequestMapping("/api/v1/alarm/subscribe")
public class SubscribeController {

    private final SubscribeService subscribe;
    private final ObjectMapper om;

    public SubscribeController(SubscribeService subscribe) {
        this(subscribe, new ObjectMapper());
    }

    @Autowired
    public SubscribeController(SubscribeService subscribe, ObjectMapper om) {
        this.subscribe = subscribe;
        this.om = om == null ? new ObjectMapper() : om;
    }

    /** 创建订阅：rise/fall 阈值（小数比例，0.05=5%）或结构化 ruleType+condition + 渠道偏好。 */
    @PostMapping
    public Map<String, Object> create(@CurrentUserId String userId,
                                      @RequestBody Map<String, Object> body) {
        String stockCode = (String) body.get("stockCode");
        String prefer = body.get("channelPrefer") == null ? null : body.get("channelPrefer").toString();
        List<String> endpointIds = parseEndpointIds(body.get("endpointIds"));
        AlertRule r;
        if (body.get("ruleType") != null && body.get("condition") != null) {
            String market = body.get("market") == null ? "A_SHARE" : body.get("market").toString();
            String ruleType = body.get("ruleType").toString();
            Object rawCond = body.get("condition");
            String condJson;
            if (rawCond instanceof String s) {
                condJson = s;
            } else {
                try {
                    condJson = om.writeValueAsString(rawCond);
                } catch (Exception e) {
                    throw new SubscribeService.BadRequestException("invalid condition");
                }
            }
            Integer cooldown = body.get("cooldownSec") instanceof Number n ? n.intValue() : null;
            r = endpointIds == null
                    ? subscribe.subscribeCondition(userId, market, stockCode, ruleType, condJson, cooldown, prefer)
                    : subscribe.subscribeCondition(userId, market, stockCode, ruleType, condJson, cooldown, prefer, endpointIds);
        } else {
            Double rise = body.get("riseThreshold") == null ? null
                    : ((Number) body.get("riseThreshold")).doubleValue();
            Double fall = body.get("fallThreshold") == null ? null
                    : ((Number) body.get("fallThreshold")).doubleValue();
            r = endpointIds == null
                    ? subscribe.subscribe(userId, stockCode, rise, fall, prefer)
                    : subscribe.subscribe(userId, stockCode, rise, fall, prefer, endpointIds);
        }
        return ApiResult.ok(Map.of(
                "subscribeId", r.getId(),
                "subscribeKey", r.getSubscribeKey(),
                "stockCode", r.getSymbol(),
                "channelPrefer", r.getChannelPrefer() == null ? "email" : r.getChannelPrefer()));
    }

    private List<String> parseEndpointIds(Object raw) {
        if (raw == null) {
            return null;
        }
        try {
            return om.convertValue(raw, new TypeReference<List<String>>() {});
        } catch (IllegalArgumentException e) {
            throw new SubscribeService.BadRequestException("invalid endpointIds");
        }
    }

    /** 退订：按 subscribeKey 停用该订阅。 */
    @DeleteMapping
    public Map<String, Object> delete(@CurrentUserId String userId,
                                      @RequestParam String subscribeKey) {
        subscribe.unsubscribeByKey(userId, subscribeKey);
        return ApiResult.ok();
    }

    /** 订阅列表（source=api）。 */
    @GetMapping
    public Map<String, Object> list(@CurrentUserId String userId) {
        return ApiResult.ok(subscribe.listApi(userId));
    }
}
