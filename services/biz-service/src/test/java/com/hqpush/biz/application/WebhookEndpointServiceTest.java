package com.hqpush.biz.application;

import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.domain.WebhookEndpointMapper;
import org.apache.ibatis.annotations.Delete;
import org.apache.ibatis.annotations.Update;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/** 端点 secret prod fail-closed：主密钥缺失时拒绝明文落库。 */
class WebhookEndpointServiceTest {

    @Test
    void prodRefusesPlaintextEndpointSecretWhenMasterKeysMissing() {
        if (System.getenv("HQ_MASTER_KEYS") != null && !System.getenv("HQ_MASTER_KEYS").isBlank()) {
            return; // 环境已注入主密钥时跳过
        }
        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        when(mapper.countByUser("uid-1")).thenReturn(0);
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "prod");
        var ex = assertThrows(SecretStorageUnavailableException.class,
                () -> svc.create("uid-1", "my-hook", "webhook", "https://example.com/hook",
                        "plain-secret", null, false));
        assertTrue(ex.getMessage().contains("HQ_MASTER_KEYS"));
        verify(mapper, never()).insert(any());
    }

    @Test
    void updateWithMaskedSecretDoesNotOverwriteRealSecret() {
        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        WebhookEndpoint existing = new WebhookEndpoint();
        existing.setId("ep-1");
        existing.setUserId("uid-1");
        existing.setSecret("v1:k1:realsecretciphertext");
        existing.setUrl("https://example.com/old");
        when(mapper.findById("ep-1")).thenReturn(existing);
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "dev");

        svc.update("uid-1", "ep-1", "my-hook", "webhook", "https://example.com/new",
                "abc***1234", null, false, 1);

        verify(mapper).update(existing);
        assertEquals("v1:k1:realsecretciphertext", existing.getSecret());
        assertEquals("https://example.com/new", existing.getUrl());
    }

    @Test
    void decryptSecretFailureThrowsFailClosed() {
        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "dev");
        assertThrows(SecretStorageUnavailableException.class, () -> svc.decryptSecret("v1:k1:not-valid-ciphertext"));
    }

    @Test
    void createRejectsPrivateAndCGNATUrls() {
        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        when(mapper.countByUser("uid-1")).thenReturn(0);
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "dev");
        for (String bad : new String[]{
                "http://example.com/hook", "https://127.0.0.1/hook", "https://10.0.0.1/hook",
                "https://100.100.100.200/hook", "https://169.254.169.254/hook",
                "https://user:pass@example.com/hook"}) {
            assertThrows(RuleService.BadRequestException.class,
                    () -> svc.create("uid-1", "hook", "webhook", bad, null, null, false));
        }
        verify(mapper, never()).insert(any());
    }

    @Test
    void backfillPlaintextEndpointSecretsFailsClosedWhenMasterKeysMissing() {
        if (System.getenv("HQ_MASTER_KEYS") != null && !System.getenv("HQ_MASTER_KEYS").isBlank()) {
            return;
        }
        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        WebhookEndpoint ep = new WebhookEndpoint();
        ep.setId("ep-1");
        ep.setSecret("plain-secret");
        when(mapper.findPlaintextSecrets()).thenReturn(List.of(ep));
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "dev");
        assertThrows(SecretStorageUnavailableException.class, svc::backfillPlaintextSecrets);
        verify(mapper, never()).updateSecretIfPlaintext(anyString(), anyString());
    }




    @Test
    void updateWithClearSecretTrueClearsStoredSecret() {
        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        WebhookEndpoint existing = new WebhookEndpoint();
        existing.setId("ep-1");
        existing.setUserId("uid-1");
        existing.setSecret("v1:k1:realsecretciphertext");
        existing.setUrl("https://example.com/old");
        when(mapper.findById("ep-1")).thenReturn(existing);
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "dev");

        var view = svc.update("uid-1", "ep-1", "my-hook", "webhook", "https://example.com/new",
                null, null, false, 1, true);

        verify(mapper).update(existing);
        assertNull(existing.getSecret());
        assertEquals(false, view.get("hasSecret"));
        assertEquals("", view.get("secretMasked"));
    }

    @Test
    void mapperUpdateAndDeleteSqlAreUserScopedAndServicePassesUserId() throws Exception {
        String updSql = String.join(" ", WebhookEndpointMapper.class
                .getMethod("update", WebhookEndpoint.class).getAnnotation(Update.class).value());
        assertTrue(updSql.contains("user_id = #{userId}"), updSql);
        var delMethod = WebhookEndpointMapper.class.getMethod("delete", String.class, String.class);
        String delSql = String.join(" ", delMethod.getAnnotation(Delete.class).value());
        assertTrue(delSql.contains("user_id = #{userId}"), delSql);

        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        WebhookEndpoint existing = new WebhookEndpoint();
        existing.setId("ep-1");
        existing.setUserId("uid-1");
        when(mapper.findById("ep-1")).thenReturn(existing);
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "dev");
        svc.delete("uid-1", "ep-1");
        verify(mapper).delete("ep-1", "uid-1");
    }

    @Test
    void resolveOwnedEnabledUsesSingleQueryAndPreservesOrder() {
        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        WebhookEndpoint ep1 = new WebhookEndpoint();
        ep1.setId("ep-1");
        ep1.setUserId("uid-1");
        ep1.setEnabled(1);
        WebhookEndpoint ep2 = new WebhookEndpoint();
        ep2.setId("ep-2");
        ep2.setUserId("uid-1");
        ep2.setEnabled(1);
        when(mapper.findOwnedEnabledByIds(eq("uid-1"), anyString())).thenReturn(List.of(ep2, ep1));
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "dev");

        List<WebhookEndpoint> out = svc.resolveOwnedEnabled("uid-1", List.of("ep-1", "ep-2", "ep-1"));
        assertEquals(List.of("ep-1", "ep-2"), out.stream().map(WebhookEndpoint::getId).toList());
        verify(mapper).findOwnedEnabledByIds("uid-1", "{\"ep-1\",\"ep-2\"}");
        verify(mapper, never()).findById(anyString());
    }

    @Test
    void mapperReadsV6FieldsWithCoalesceAndWritesHealthReset() throws Exception {
        String cols = WebhookEndpointMapper.COLS;
        assertTrue(cols.contains("COALESCE(quiet_hours_json, '') AS quietHoursJson"), cols);
        assertTrue(cols.contains("COALESCE(batch_window_sec, 0) AS batchWindowSec"), cols);
        assertTrue(cols.contains("COALESCE(health_status, 'healthy') AS healthStatus"), cols);
        assertTrue(cols.contains("COALESCE(consecutive_failures, 0) AS consecutiveFailures"), cols);
        assertTrue(cols.contains("last_error_at AS lastErrorAt"), cols);

        String insertSql = String.join(" ", WebhookEndpointMapper.class
                .getMethod("insert", WebhookEndpoint.class).getAnnotation(
                        org.apache.ibatis.annotations.Insert.class).value());
        assertTrue(insertSql.contains("quiet_hours_json") && insertSql.contains("batch_window_sec"), insertSql);
        assertTrue(insertSql.contains("health_status") && insertSql.contains("consecutive_failures"), insertSql);
        String updateSql = String.join(" ", WebhookEndpointMapper.class
                .getMethod("update", WebhookEndpoint.class).getAnnotation(Update.class).value());
        assertTrue(updateSql.contains("quiet_hours_json = #{quietHoursJson}"), updateSql);
        assertTrue(updateSql.contains("batch_window_sec = #{batchWindowSec}"), updateSql);
        String healthSql = String.join(" ", WebhookEndpointMapper.class
                .getMethod("markHealthy", String.class, String.class).getAnnotation(Update.class).value());
        assertTrue(healthSql.contains("health_status = 'healthy'"), healthSql);
        assertTrue(healthSql.contains("consecutive_failures = 0"), healthSql);
        assertTrue(healthSql.contains("user_id = #{userId}"), healthSql);
    }

    @Test
    void createAndUpdatePersistQuietHoursAndBatchWindow() {
        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        when(mapper.countByUser("uid-1")).thenReturn(0);
        doAnswer(inv -> {
            inv.<WebhookEndpoint>getArgument(0).setId("ep-1");
            return 1;
        }).when(mapper).insert(any(WebhookEndpoint.class));
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "dev");

        var view = svc.create("uid-1", "hook", "webhook", "https://example.com/hook", null, null, false,
                "{\"start\":\"22:00\",\"end\":\"08:00\",\"tz\":\"Asia/Shanghai\"}", 10);
        org.mockito.ArgumentCaptor<WebhookEndpoint> cap =
                org.mockito.ArgumentCaptor.forClass(WebhookEndpoint.class);
        verify(mapper).insert(cap.capture());
        WebhookEndpoint saved = cap.getValue();
        assertEquals("{\"start\":\"22:00\",\"end\":\"08:00\",\"tz\":\"Asia/Shanghai\"}",
                saved.getQuietHoursJson());
        assertEquals(10, saved.getBatchWindowSec());
        assertEquals("healthy", saved.getHealthStatus());
        assertEquals(0, saved.getConsecutiveFailures());
        assertEquals(10, view.get("batchWindowSec"));
        assertEquals("healthy", view.get("healthStatus"));
        assertTrue(String.valueOf(view.get("quietHoursJson")).contains("22:00"));

        WebhookEndpoint existing = new WebhookEndpoint();
        existing.setId("ep-1");
        existing.setUserId("uid-1");
        existing.setQuietHoursJson("{\"start\":\"22:00\",\"end\":\"08:00\",\"tz\":\"Asia/Shanghai\"}");
        existing.setBatchWindowSec(10);
        existing.setHealthStatus("healthy");
        when(mapper.findById("ep-1")).thenReturn(existing);

        svc.update("uid-1", "ep-1", "hook2", "webhook", "https://example.com/hook2", null, null, false, 1);
        assertEquals(10, existing.getBatchWindowSec());
        assertNotNull(existing.getQuietHoursJson());

        svc.update("uid-1", "ep-1", "hook2", "webhook", "https://example.com/hook2", null, null, false, 1,
                false, "", 30, true, true);
        assertNull(existing.getQuietHoursJson());
        assertEquals(30, existing.getBatchWindowSec());
    }

    @Test
    void createRejectsMalformedQuietHoursAndBatchWindow() {
        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        when(mapper.countByUser("uid-1")).thenReturn(0);
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "dev");
        for (String bad : new String[]{"not-json", "{}", "{\"start\":\"25:00\",\"end\":\"08:00\",\"tz\":\"Asia/Shanghai\"}",
                "{\"start\":\"22:00\",\"end\":\"08:00\",\"tz\":\"Bad/Zone\"}"}) {
            assertThrows(RuleService.BadRequestException.class, () ->
                    svc.create("uid-1", "hook", "webhook", "https://example.com/hook", null, null, false,
                            bad, 0));
        }
        assertThrows(RuleService.BadRequestException.class, () ->
                svc.create("uid-1", "hook", "webhook", "https://example.com/hook", null, null, false,
                        null, -1));
        assertThrows(RuleService.BadRequestException.class, () ->
                svc.create("uid-1", "hook", "webhook", "https://example.com/hook", null, null, false,
                        null, 3601));
        verify(mapper, never()).insert(any());
    }

    @Test
    void testEndpointSuccessResetsHealthStatusAndFailures() {
        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        WebhookEndpoint ep = new WebhookEndpoint();
        ep.setId("ep-1");
        ep.setUserId("uid-1");
        ep.setName("hook");
        ep.setEndpointType("webhook");
        ep.setUrl("https://example.com/hook");
        ep.setHealthStatus("unhealthy");
        ep.setConsecutiveFailures(3);
        when(mapper.findById("ep-1")).thenReturn(ep);
        when(alertProxy.testEndpoint(any())).thenReturn(Map.of(
                "code", 0, "msg", "ok", "data", Map.of("delivered", true, "status_code", 200)));
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "dev");

        Map<String, Object> resp = svc.testEndpoint("uid-1", "ep-1");
        assertEquals(0, resp.get("code"));
        verify(mapper).markHealthy("ep-1", "uid-1");
        assertEquals("healthy", ep.getHealthStatus());
        assertEquals(0, ep.getConsecutiveFailures());
        assertNull(ep.getLastErrorAt());
    }

    @Test
    void testEndpointFailureDoesNotResetHealth() {
        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        WebhookEndpoint ep = new WebhookEndpoint();
        ep.setId("ep-1");
        ep.setUserId("uid-1");
        ep.setUrl("https://example.com/hook");
        when(mapper.findById("ep-1")).thenReturn(ep);
        when(alertProxy.testEndpoint(any())).thenReturn(Map.of("code", 50312, "msg", "down"));
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "dev");
        svc.testEndpoint("uid-1", "ep-1");
        verify(mapper, never()).markHealthy(anyString(), anyString());
    }

    @Test
    void previewTemplateRendersBuiltInSampleWithoutNetwork() {
        WebhookEndpointMapper mapper = Mockito.mock(WebhookEndpointMapper.class);
        AlertProxyService alertProxy = Mockito.mock(AlertProxyService.class);
        WebhookEndpointService svc = new WebhookEndpointService(mapper, alertProxy, "dev");
        String tmpl = "{{symbol}} {{name}} {{price}} {{pct}} {{hit_reason}} {{event_type}} {{unknown}}";
        Map<String, Object> out = svc.previewTemplate("webhook", tmpl);
        @SuppressWarnings("unchecked")
        Map<String, String> sample = (Map<String, String>) out.get("sample");
        String rendered = String.valueOf(out.get("rendered"));
        assertEquals("600519", sample.get("symbol"));
        assertTrue(rendered.contains("600519"));
        assertTrue(rendered.contains("贵州茅台"));
        assertTrue(rendered.contains("1500.00"));
        assertTrue(rendered.contains("+3.52%"));
        assertTrue(rendered.contains("radar_enter"));
        assertFalse(rendered.contains("{{symbol}}"));
        assertTrue(rendered.contains("{{unknown}}"), "未识别占位符原样保留");
        verifyNoInteractions(mapper, alertProxy);

        assertThrows(RuleService.BadRequestException.class, () ->
                svc.previewTemplate("telegram", "{{symbol}}"));
    }
}
