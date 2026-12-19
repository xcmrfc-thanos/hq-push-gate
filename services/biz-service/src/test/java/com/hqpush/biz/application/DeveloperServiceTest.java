package com.hqpush.biz.application;

import com.hqpush.biz.domain.DeveloperMapper;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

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
}
