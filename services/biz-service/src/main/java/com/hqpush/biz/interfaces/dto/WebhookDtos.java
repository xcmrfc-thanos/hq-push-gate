package com.hqpush.biz.interfaces.dto;

import com.fasterxml.jackson.databind.JsonNode;

/**
 * 多端点 Webhook/IM 管理接口请求 DTO 集合（Java 21 Record）。
 */
public final class WebhookDtos {

    private WebhookDtos() {
    }

    public record WebhookCreateRequest(
            String name,
            String endpointType,
            String url,
            String secret,
            String templateBody,
            Boolean tradingHoursOnly,
            JsonNode quietHoursJson,
            Integer batchWindowSec) {
    }

    public record WebhookUpdateRequest(
            String name,
            String endpointType,
            String url,
            String secret,
            String templateBody,
            Boolean tradingHoursOnly,
            Boolean enabled,
            Boolean clearSecret,
            JsonNode quietHoursJson,
            Integer batchWindowSec) {
    }

    public record TemplatePreviewRequest(String endpointType, String templateBody) {
    }
}
