package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.ConflictException;
import com.hqpush.biz.application.exception.SecretStorageUnavailableException;
import com.hqpush.biz.domain.DeveloperConfig;
import com.hqpush.biz.infrastructure.persistence.DeveloperMapper;
import com.hqpush.biz.infrastructure.security.OpenApiVerifier;
import com.hqpush.biz.infrastructure.security.SecretBox;
import org.junit.jupiter.api.Test;
import org.springframework.dao.DuplicateKeyException;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.*;

/** DeveloperService 单测：pushMode 校验、DuplicateKeyException->409 与 SecretBox fail-closed。 */
class DeveloperServiceTest {

    private static final String TEST_KEY = "k1=" + "01".repeat(32);

    @Test
    void createValidatesPushModeEncryptsSecretAndMapsDuplicateKeyTo409() {
        DeveloperMapper devs = mock(DeveloperMapper.class);
        DeveloperService svc = new DeveloperService(devs, new SecretBox(TEST_KEY));

        assertThrows(BadRequestException.class, () -> svc.create("uid-1", "ftp"));

        when(devs.findByUser("uid-1")).thenReturn(null);
        DeveloperService.Issued issued = svc.create("uid-1", "webhook");
        assertTrue(issued.cfg().getAccessKey().startsWith("ak_"));
        assertTrue(issued.cfg().getAppSecret().startsWith("v1:k1:"));
        assertTrue(issued.plainSecret().startsWith("sk_"));
        assertEquals("webhook", issued.cfg().getPushMode());

        when(devs.findByUser("uid-race")).thenReturn(null);
        doThrow(new DuplicateKeyException("dup")).when(devs).insert(any(DeveloperConfig.class));
        assertThrows(ConflictException.class, () -> svc.create("uid-race", "ws"));
    }

    @Test
    void failsClosedWhenMasterKeysMissing() {
        DeveloperMapper devs = mock(DeveloperMapper.class);
        when(devs.findByUser("uid-1")).thenReturn(null);
        DeveloperService svc = new DeveloperService(devs, new SecretBox(""));
        assertThrows(SecretStorageUnavailableException.class, () -> svc.create("uid-1", "ws"));
        verify(devs, never()).insert(any());
    }

    @Test
    void rotateAndUpdatePushInvalidateOpenApiVerifierCache() {
        DeveloperMapper devs = mock(DeveloperMapper.class);
        OpenApiVerifier verifier = mock(OpenApiVerifier.class);
        DeveloperConfig existing = new DeveloperConfig();
        existing.setUserId("uid-1");
        existing.setAccessKey("ak_cached");
        existing.setAppSecret("v1:k1:old");
        existing.setPushMode("ws");
        when(devs.findByUser("uid-1")).thenReturn(existing);

        DeveloperService svc = new DeveloperService(devs, new SecretBox(TEST_KEY), verifier);
        svc.rotate("uid-1");
        svc.updatePush("uid-1", "webhook");
        verify(verifier, times(2)).invalidateDeveloperCache("ak_cached");
    }
}
