package com.hqpush.biz.interfaces.controller;

import com.fasterxml.jackson.databind.JsonNode;
import com.hqpush.biz.application.WebhookEndpointService;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.infrastructure.redis.RateLimiter;
import com.hqpush.biz.interfaces.dto.ApiResult;
import com.hqpush.biz.interfaces.dto.WebhookDtos;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

import java.util.Map;

/**
 * 多端点 Webhook/IM 管理、模板预览与连通性测试接口（{@code /api/v1/hooks/endpoints}）。
 */
@RestController
@RequestMapping("/api/v1/hooks/endpoints")
public class WebhookEndpointController {

    private final WebhookEndpointService endpoints;
    private final RateLimiter rateLimiter;

    public WebhookEndpointController(WebhookEndpointService endpoints, RateLimiter rateLimiter) {
        this.endpoints = endpoints;
        this.rateLimiter = rateLimiter;
    }

    @GetMapping
    public Map<String, Object> list(@CurrentUserId String userId) {
        return ApiResult.ok(endpoints.listMasked(userId));
    }

    @PostMapping
    public Map<String, Object> create(@CurrentUserId String userId,
                                      @RequestBody WebhookDtos.WebhookCreateRequest body) {
        return ApiResult.ok(endpoints.create(
                userId,
                body.name(),
                body.endpointType(),
                body.url(),
                body.secret(),
                body.templateBody(),
                Boolean.TRUE.equals(body.tradingHoursOnly()),
                quietHoursString(body.quietHoursJson()),
                body.batchWindowSec()));
    }

    @PutMapping("/{id}")
    public Map<String, Object> update(@CurrentUserId String userId,
                                      @PathVariable("id") String id,
                                      @RequestBody WebhookDtos.WebhookUpdateRequest body) {
        boolean enabled = !Boolean.FALSE.equals(body.enabled());
        boolean clearSecret = Boolean.TRUE.equals(body.clearSecret());
        boolean quietProvided = body.quietHoursJson() != null;
        boolean batchProvided = body.batchWindowSec() != null;
        return ApiResult.ok(endpoints.update(
                userId,
                id,
                body.name(),
                body.endpointType(),
                body.url(),
                body.secret(),
                body.templateBody(),
                Boolean.TRUE.equals(body.tradingHoursOnly()),
                enabled,
                clearSecret,
                quietHoursString(body.quietHoursJson()),
                body.batchWindowSec(),
                quietProvided,
                batchProvided));
    }

    @PostMapping("/preview-template")
    public Map<String, Object> previewTemplate(@CurrentUserId String userId,
                                               @RequestBody WebhookDtos.TemplatePreviewRequest body) {
        return ApiResult.ok(endpoints.previewTemplate(
                body == null ? null : body.endpointType(),
                body == null ? null : body.templateBody()));
    }

    @DeleteMapping("/{id}")
    public Map<String, Object> delete(@CurrentUserId String userId,
                                      @PathVariable("id") String id) {
        endpoints.delete(userId, id);
        return ApiResult.ok();
    }

    @PostMapping("/{id}/test")
    public ResponseEntity<Map<String, Object>> test(@CurrentUserId String userId,
                                                    @PathVariable("id") String id) {
        rateLimiter.checkAccountAction(userId);
        Map<String, Object> result = endpoints.testEndpoint(userId, id);
        return ResponseEntity.status(statusOf(result)).body(result);
    }

    private static String quietHoursString(JsonNode node) {
        if (node == null || node.isNull() || node.isMissingNode()) {
            return null;
        }
        return node.isTextual() ? node.asText() : node.toString();
    }

    private static HttpStatus statusOf(Map<String, Object> result) {
        Object codeObj = result == null ? null : result.get("code");
        int code = codeObj instanceof Number n ? n.intValue() : 0;
        if (code == 0) {
            return HttpStatus.OK;
        }
        if (code == 40010) {
            return HttpStatus.BAD_REQUEST;
        }
        if (code == 50313) {
            return HttpStatus.SERVICE_UNAVAILABLE;
        }
        if (code >= 50000) {
            return HttpStatus.BAD_GATEWAY;
        }
        if (code >= 40000) {
            return HttpStatus.BAD_REQUEST;
        }
        return HttpStatus.OK;
    }
}
