package com.hqpush.biz.interfaces.controller;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.WebhookEndpointService;
import com.hqpush.biz.infrastructure.redis.RateLimiter;
import com.hqpush.biz.interfaces.dto.WebhookDtos;
import org.junit.jupiter.api.Test;
import org.springframework.http.ResponseEntity;

import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** WebhookEndpointController 单测：Record DTO、模板预览与连通性测试状态码映射。 */
class WebhookEndpointControllerTest {

    private final ObjectMapper om = new ObjectMapper();

    @Test
    void createUpdatePreviewAndTestDelegateCleanly() throws Exception {
        WebhookEndpointService svc = mock(WebhookEndpointService.class);
        RateLimiter rl = mock(RateLimiter.class);
        when(svc.create(eq("u-1"), eq("hook"), eq("webhook"), eq("https://example.com/h"),
                isNull(), isNull(), eq(false), eq("{\"start\":\"22:00\",\"end\":\"08:00\",\"tz\":\"Asia/Shanghai\"}"),
                eq(10))).thenReturn(Map.of("id", "ep-1"));
        when(svc.update(eq("u-1"), eq("ep-1"), eq("hook2"), eq("webhook"), eq("https://example.com/h"),
                isNull(), isNull(), eq(false), eq(true), eq(true), isNull(), isNull(), eq(false), eq(false)))
                .thenReturn(Map.of("id", "ep-1"));
        when(svc.previewTemplate("webhook", "{{symbol}}")).thenReturn(Map.of("rendered", "600519"));
        when(svc.testEndpoint("u-1", "ep-1")).thenReturn(Map.of("code", 50312, "msg", "failed"));

        WebhookEndpointController c = new WebhookEndpointController(svc, rl);
        assertEquals(0, c.create("u-1", new WebhookDtos.WebhookCreateRequest(
                "hook", "webhook", "https://example.com/h", null, null, false,
                om.readTree("{\"start\":\"22:00\",\"end\":\"08:00\",\"tz\":\"Asia/Shanghai\"}"), 10)).get("code"));
        assertEquals(0, c.update("u-1", "ep-1", new WebhookDtos.WebhookUpdateRequest(
                "hook2", "webhook", "https://example.com/h", null, null, false, true, true, null, null)).get("code"));
        assertEquals(0, c.previewTemplate("u-1",
                new WebhookDtos.TemplatePreviewRequest("webhook", "{{symbol}}")).get("code"));

        ResponseEntity<Map<String, Object>> testResp = c.test("u-1", "ep-1");
        assertEquals(502, testResp.getStatusCode().value());
        verify(rl).checkAccountAction("u-1");
    }
}
