package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AlertProxyService;
import com.hqpush.biz.application.PrivacyService;
import com.hqpush.biz.application.RateLimiter;
import org.junit.jupiter.api.Test;

import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class MeControllerTest {

    @Test
    void exportUsesAuthenticatedUidAndRateLimits() {
        PrivacyService privacy = mock(PrivacyService.class);
        RateLimiter rateLimiter = mock(RateLimiter.class);
        MeController c = new MeController(privacy, rateLimiter);
        when(privacy.exportUserData("uid-1")).thenReturn(Map.of("user", Map.of("id", "uid-1")));
        Map<String, Object> resp = c.export("uid-1");
        assertEquals(0, resp.get("code"));
        verify(rateLimiter).checkAccountAction("uid-1");
        verify(privacy).exportUserData("uid-1");
    }

    @Test
    @SuppressWarnings("unchecked")
    void deleteAccountUsesAuthenticatedUidAndChecksPassword() {
        PrivacyService privacy = mock(PrivacyService.class);
        RateLimiter rateLimiter = mock(RateLimiter.class);
        MeController c = new MeController(privacy, rateLimiter);
        when(privacy.deleteAccount("uid-1", "secret")).thenReturn(Map.of("user", 1));
        Map<String, Object> resp = c.deleteAccount("uid-1", Map.of("password", "secret"));
        assertEquals(0, resp.get("code"));
        Map<String, Object> data = (Map<String, Object>) resp.get("data");
        assertEquals(true, data.get("deleted"));
        verify(rateLimiter).checkAccountAction("uid-1");
        verify(privacy).deleteAccount("uid-1", "secret");
    }

    @Test
    void deleteAccountPostAcceptsCurrentPasswordAlias() {
        PrivacyService privacy = mock(PrivacyService.class);
        RateLimiter rateLimiter = mock(RateLimiter.class);
        MeController c = new MeController(privacy, rateLimiter);
        when(privacy.deleteAccount("uid-2", "secret2")).thenReturn(Map.of("user", 1));
        Map<String, Object> resp = c.deleteAccountPost("uid-2", Map.of("current_password", "secret2"));
        assertEquals(0, resp.get("code"));
        verify(privacy).deleteAccount("uid-2", "secret2");
    }

    @Test
    void rateLimitExceededBlocksBeforePrivacyAction() {
        PrivacyService privacy = mock(PrivacyService.class);
        RateLimiter rateLimiter = mock(RateLimiter.class);
        MeController c = new MeController(privacy, rateLimiter);
        doThrow(new RateLimiter.RateLimitExceededException(30))
                .when(rateLimiter).checkAccountAction("uid-3");
        assertThrows(RateLimiter.RateLimitExceededException.class,
                () -> c.export("uid-3"));
        assertThrows(RateLimiter.RateLimitExceededException.class,
                () -> c.deleteAccount("uid-3", Map.of("password", "x")));
        verify(privacy, never()).exportUserData(anyString());
        verify(privacy, never()).deleteAccount(anyString(), any());
    }

    @Test
    void alertsControllerUsesResolvedCurrentUserId() {
        AlertProxyService alerts = mock(AlertProxyService.class);
        AlertsController c = new AlertsController(alerts);
        when(alerts.pull("uid-9", 0L, 50)).thenReturn(Map.of("code", 0));
        when(alerts.ack("uid-9", "delivery-1")).thenReturn(true);
        Map<String, Object> pulled = c.pull("uid-9", 0L, 50);
        assertEquals(0, pulled.get("code"));
        Map<String, Object> acked = c.ack("uid-9", Map.of("delivery_id", "delivery-1"));
        assertEquals(0, acked.get("code"));
        verify(alerts).pull("uid-9", 0L, 50);
        verify(alerts).ack("uid-9", "delivery-1");
    }
}
