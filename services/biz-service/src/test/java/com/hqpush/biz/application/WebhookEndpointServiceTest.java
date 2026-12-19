package com.hqpush.biz.application;

import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.domain.WebhookEndpointMapper;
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
}
