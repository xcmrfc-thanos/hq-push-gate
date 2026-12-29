package com.hqpush.biz.interfaces.dto;

import com.fasterxml.jackson.databind.JsonNode;

import java.util.List;

/**
 * 预警规则与开放订阅接口请求 DTO 集合（Java 21 Record）。
 */
public final class RuleDtos {

    private RuleDtos() {
    }

    public record RuleStatusRequest(Integer status) {
    }

    public record BatchRuleStatusRequest(List<String> ids, Integer status) {
    }

    public record DryRunRequest(String market, String symbol, String ruleType, JsonNode condition) {
    }

    /** 规范结构化订阅请求体（无旧阈值/代码字段别名）。 */
    public record SubscribeRequest(String market, String symbol, String ruleType,
                                   JsonNode condition, Integer cooldownSec,
                                   String channelPrefer, List<String> endpointIds) {
    }
}
