package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.WebhookEndpointService;
import org.junit.jupiter.api.Test;

import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class WebhookEndpointControllerTest {

    @Test
    void previewTemplateDelegatesToService() {
        WebhookEndpointService svc = mock(WebhookEndpointService.class);
        when(svc.previewTemplate("webhook", "{{symbol}} {{price}}"))
                .thenReturn(Map.of("rendered", "600519 1500.00", "sample", Map.of("symbol", "600519")));
        WebhookEndpointController controller = new WebhookEndpointController(svc);
        Map<String, Object> resp = controller.previewTemplate("u-1",
                Map.of("endpointType", "webhook", "templateBody", "{{symbol}} {{price}}"));
        assertEquals(0, resp.get("code"));
        @SuppressWarnings("unchecked")
        Map<String, Object> data = (Map<String, Object>) resp.get("data");
        assertEquals("600519 1500.00", data.get("rendered"));
        verify(svc).previewTemplate("webhook", "{{symbol}} {{price}}");
    }

    @Test
    void createAndUpdatePassQuietHoursAndBatchWindow() {
        WebhookEndpointService svc = mock(WebhookEndpointService.class);
        when(svc.create(anyString(), any(), any(), any(), any(), any(), anyBoolean(), any(), any()))
                .thenReturn(Map.of("id", "ep-1"));
        when(svc.update(anyString(), anyString(), any(), any(), any(), any(), any(), anyBoolean(),
                anyInt(), anyBoolean(), any(), any(), anyBoolean(), anyBoolean()))
                .thenReturn(Map.of("id", "ep-1"));
        WebhookEndpointController controller = new WebhookEndpointController(svc);
        controller.create("u-1", Map.of(
                "name", "hook",
                "endpointType", "webhook",
                "url", "https://example.com/hook",
                "quietHoursJson", "{\"start\":\"22:00\",\"end\":\"08:00\",\"tz\":\"Asia/Shanghai\"}",
                "batchWindowSec", 10));
        verify(svc).create(eq("u-1"), eq("hook"), eq("webhook"), eq("https://example.com/hook"),
                isNull(), isNull(), eq(false),
                eq("{\"start\":\"22:00\",\"end\":\"08:00\",\"tz\":\"Asia/Shanghai\"}"), eq(10));

        controller.update("u-1", "ep-1", Map.of(
                "name", "hook",
                "endpointType", "webhook",
                "url", "https://example.com/hook",
                "quietHoursJson", "",
                "batchWindowSec", 30));
        verify(svc).update(eq("u-1"), eq("ep-1"), eq("hook"), eq("webhook"),
                eq("https://example.com/hook"), isNull(), isNull(), eq(false), eq(1), eq(false),
                eq(""), eq(30), eq(true), eq(true));
    }
}
