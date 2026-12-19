package com.hqpush.biz.application;

import com.hqpush.biz.domain.DeveloperMapper;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

import com.hqpush.biz.domain.DeveloperConfig;
import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/** 开发者 app_secret：prod 下 HQ_MASTER_KEYS 未配置时 fail-closed，不落明文。 */
class DeveloperServiceTest {

    @Test
    void prodRefusesToStorePlaintextWhenMasterKeysMissing() {
        DeveloperMapper devs = Mockito.mock(DeveloperMapper.class);
        when(devs.findByUser("uid-1")).thenReturn(null);
        DeveloperService svc = new DeveloperService(devs, "prod");
        String prev = System.getenv("HQ_MASTER_KEYS");
        assertNull(System.getenv("HQ_MASTER_KEY")); // 测试环境不应注入主密钥
        var ex = assertThrows(SecretStorageUnavailableException.class, () -> svc.create("uid-1", "ws", null));
        assertTrue(ex.getMessage().contains("HQ_MASTER_KEYS"));
        verify(devs, never()).insert(any());
    }

    @Test
    void backfillPlaintextSecretsFailsClosedWhenMasterKeysMissing() {
        if (System.getenv("HQ_MASTER_KEYS") != null && !System.getenv("HQ_MASTER_KEYS").isBlank()) {
            return;
        }
        DeveloperMapper devs = Mockito.mock(DeveloperMapper.class);
        DeveloperConfig c = new DeveloperConfig();
        c.setUserId("uid-1");
        c.setAppSecret("sk_plaintext_legacy");
        when(devs.findPlaintextSecrets()).thenReturn(List.of(c));
        DeveloperService svc = new DeveloperService(devs, "prod");
        assertThrows(SecretStorageUnavailableException.class, svc::backfillPlaintextSecrets);
        verify(devs, never()).updateSecretIfPlaintext(anyString(), anyString());
    }

    @Test
    void backfillNoopWhenNoPlaintextRows() {
        DeveloperMapper devs = Mockito.mock(DeveloperMapper.class);
        when(devs.findPlaintextSecrets()).thenReturn(List.of());
        DeveloperService svc = new DeveloperService(devs, "dev");
        assertEquals(0, svc.backfillPlaintextSecrets());
    }
}
