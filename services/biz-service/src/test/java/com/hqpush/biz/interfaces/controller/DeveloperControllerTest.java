package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.DeveloperService;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.domain.DeveloperConfig;
import com.hqpush.biz.interfaces.dto.DeveloperDtos;
import org.junit.jupiter.api.Test;

import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/** DeveloperController 单测：未配置抛出 404 NotFoundException、脱敏返回与 pushMode 更新。 */
class DeveloperControllerTest {

    @Test
    void getConfigThrowsNotFoundInsteadOfHttp200WhenMissing() {
        DeveloperService devs = mock(DeveloperService.class);
        when(devs.getByUser("uid-missing")).thenReturn(null);
        DeveloperController c = new DeveloperController(devs);

        assertThrows(NotFoundException.class, () -> c.get("uid-missing"));
    }

    @Test
    @SuppressWarnings("unchecked")
    void getCreateRotateAndUpdatePushOmitHookUrl() {
        DeveloperService devs = mock(DeveloperService.class);
        DeveloperConfig cfg = new DeveloperConfig();
        cfg.setUserId("uid-1");
        cfg.setAccessKey("ak_123");
        cfg.setAppSecret("v1:k1:cipher");
        cfg.setPushMode("ws");
        when(devs.getByUser("uid-1")).thenReturn(cfg);
        when(devs.create("uid-1", "webhook")).thenReturn(new DeveloperService.Issued(cfg, "sk_plain"));
        when(devs.rotate("uid-1")).thenReturn(new DeveloperService.Issued(cfg, "sk_rotated"));

        DeveloperController c = new DeveloperController(devs);
        Map<String, Object> got = (Map<String, Object>) c.get("uid-1").get("data");
        assertEquals("ak_123", got.get("access_key"));
        assertEquals("********", got.get("app_secret"));
        assertFalse(got.containsKey("hook_url"));

        Map<String, Object> created = (Map<String, Object>) c.create("uid-1",
                new DeveloperDtos.CreateDeveloperRequest("webhook")).get("data");
        assertEquals("sk_plain", created.get("app_secret"));

        Map<String, Object> rotated = (Map<String, Object>) c.rotate("uid-1").get("data");
        assertEquals("sk_rotated", rotated.get("app_secret"));

        c.updatePush("uid-1", new DeveloperDtos.UpdatePushModeRequest("ws"));
        verify(devs).updatePush("uid-1", "ws");
    }
}
