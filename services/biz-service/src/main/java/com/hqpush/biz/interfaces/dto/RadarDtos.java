package com.hqpush.biz.interfaces.dto;

import com.fasterxml.jackson.databind.JsonNode;

import java.util.List;

/**
 * 策略雷达接口请求 DTO 集合（Java 21 Record）。
 */
public final class RadarDtos {

    private RadarDtos() {
    }

    public record RadarUpsertRequest(
            String name,
            String market,
            JsonNode condition,
            JsonNode filters,
            String sortBy,
            Integer intervalSec,
            String channelPrefer,
            List<String> endpointIds,
            Boolean tradingHoursOnly,
            Integer cooldownSec) {
    }

    public record RadarStatusRequest(Integer status) {
    }
}
