package com.hqpush.biz.application;

import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.domain.WebhookEndpointMapper;
import org.apache.ibatis.annotations.Delete;
import org.apache.ibatis.annotations.Update;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

import java.util.List;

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
}
