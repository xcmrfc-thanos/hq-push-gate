package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.SecretStorageUnavailableException;
import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.infrastructure.client.AlertProxyService;
import com.hqpush.biz.infrastructure.persistence.WebhookEndpointMapper;
import com.hqpush.biz.infrastructure.security.SecretBox;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/**
 * WebhookEndpointService 单测：12 个规范模板变量预览、fail-closed 加密、静默时段与健康度复位。
 */
class WebhookEndpointServiceTest {

    private static final String TEST_KEY = "k1=" + "02".repeat(32);

    private WebhookEndpointMapper mapper;
    private AlertProxyService alertProxy;
    private SecretBox secretBox;
    private WebhookEndpointService svc;

    @BeforeEach
    void setup() {
        mapper = mock(WebhookEndpointMapper.class);
        alertProxy = mock(AlertProxyService.class);
        secretBox = new SecretBox(TEST_KEY);
        svc = new WebhookEndpointService(mapper, alertProxy, secretBox, new ObjectMapper());
    }

    @Test
    void createAndUpdateUseSecretBoxFailClosedAndPersistGovernanceFields() {
        WebhookEndpointService unconfigured = new WebhookEndpointService(
                mapper, alertProxy, new SecretBox(""), new ObjectMapper());
        when(mapper.countByUser("uid-1")).thenReturn(0);
        assertThrows(SecretStorageUnavailableException.class, () ->
                unconfigured.create("uid-1", "hook", "webhook", "https://example.com/hook",
                        "plain-secret", null, false, null, 0));

        doAnswer(inv -> {
            inv.<WebhookEndpoint>getArgument(0).setId("ep-1");
            return 1;
        }).when(mapper).insert(any(WebhookEndpoint.class));
        Map<String, Object> view = svc.create("uid-1", "hook", "webhook", "https://example.com/hook",
                "my-secret", null, true, "{\"start\":\"22:00\",\"end\":\"08:00\",\"tz\":\"Asia/Shanghai\"}", 15);
        ArgumentCaptor<WebhookEndpoint> cap = ArgumentCaptor.forClass(WebhookEndpoint.class);
        verify(mapper).insert(cap.capture());
        assertTrue(cap.getValue().getSecret().startsWith("v1:k1:"));
        assertTrue(cap.getValue().isTradingHoursOnly());
        assertTrue(cap.getValue().isEnabled());
        assertEquals(15, view.get("batchWindowSec"));
        assertEquals("********", view.get("secretMasked"));
    }

    @Test
    void previewTemplateExposesUnified12CanonicalVariables() {
        List<String> expectedVars = List.of(
                "event_type", "market", "trigger_time", "symbol", "name", "price",
                "pct", "title", "detail", "radar_name", "count", "symbols_text");
        String tmpl = expectedVars.stream().map(v -> "{{" + v + "}}").reduce((a, b) -> a + "|" + b).orElse("")
                + "|{{unknown}}";

        Map<String, Object> out = svc.previewTemplate("webhook", tmpl);
        @SuppressWarnings("unchecked")
        Map<String, String> sample = (Map<String, String>) out.get("sample");
        @SuppressWarnings("unchecked")
        List<String> vars = (List<String>) out.get("variables");
        String rendered = String.valueOf(out.get("rendered"));

        assertEquals(12, sample.size());
        assertEquals(expectedVars, vars);
        for (String key : expectedVars) {
            assertTrue(sample.containsKey(key), "missing sample var: " + key);
            assertFalse(rendered.contains("{{" + key + "}}"), "placeholder not rendered: " + key);
        }
        assertTrue(rendered.contains("{{unknown}}"));
        assertThrows(BadRequestException.class, () -> svc.previewTemplate("telegram", "{{symbol}}"));
    }

    @Test
    void testEndpointSuccessResetsHealthAndPassesEndpointId() {
        WebhookEndpoint ep = new WebhookEndpoint();
        ep.setId("ep-1");
        ep.setUserId("uid-1");
        ep.setName("hook");
        ep.setEndpointType("webhook");
        ep.setUrl("https://example.com/hook");
        ep.setSecret(secretBox.encrypt("s3cr3t"));
        ep.setHealthStatus("degraded");
        when(mapper.findById("ep-1")).thenReturn(ep);
        when(alertProxy.testEndpoint(any())).thenReturn(Map.of("code", 0, "msg", "ok"));

        Map<String, Object> resp = svc.testEndpoint("uid-1", "ep-1");
        assertEquals(0, resp.get("code"));
        verify(mapper).markHealthy("ep-1", "uid-1");
        verify(alertProxy).testEndpoint(argThat(m -> "ep-1".equals(m.get("endpoint_id"))
                && "s3cr3t".equals(m.get("target_secret"))));
    }
}
