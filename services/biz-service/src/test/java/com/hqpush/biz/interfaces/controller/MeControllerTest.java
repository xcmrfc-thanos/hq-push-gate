package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.PrivacyService;
import com.hqpush.biz.application.exception.RateLimitExceededException;
import com.hqpush.biz.infrastructure.client.AlertProxyService;
import com.hqpush.biz.infrastructure.redis.RateLimiter;
import com.hqpush.biz.interfaces.dto.AuthDtos;
import org.junit.jupiter.api.Test;

import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/** MeController 与 AlertsController 单测（单一 DELETE /account 与 password 字段）。 */
class MeControllerTest {

    @Test
    @SuppressWarnings("unchecked")
    void exportAndDeleteAccountRateLimitAndUseCanonicalPassword() {
        PrivacyService privacy = mock(PrivacyService.class);
        RateLimiter rl = mock(RateLimiter.class);
        when(privacy.exportUserData("uid-1")).thenReturn(Map.of("user", Map.of("id", "uid-1")));
        when(privacy.deleteAccount("uid-1", "secret")).thenReturn(Map.of("user", 1));

        MeController c = new MeController(privacy, rl);
        assertEquals(0, c.export("uid-1").get("code"));
        Map<String, Object> del = c.deleteAccount("uid-1", new AuthDtos.DeleteAccountRequest("secret"));
        assertEquals(true, ((Map<String, Object>) del.get("data")).get("deleted"));
        verify(rl, times(2)).checkAccountAction("uid-1");

        doThrow(new RateLimitExceededException(30)).when(rl).checkAccountAction("uid-2");
        assertThrows(RateLimitExceededException.class, () -> c.export("uid-2"));
    }

    @Test
    void alertsControllerDelegatesPullAndAck() {
        AlertProxyService proxy = mock(AlertProxyService.class);
        when(proxy.pull("uid-9", 0L, 50)).thenReturn(Map.of("code", 0));
        when(proxy.ack("uid-9", "del-1")).thenReturn(true);

        AlertsController c = new AlertsController(proxy);
        assertEquals(0, c.pull("uid-9", 0L, 50).get("code"));
        assertEquals(0, c.ack("uid-9", new AuthDtos.AlertAckRequest("del-1")).get("code"));
        verify(proxy).ack("uid-9", "del-1");
    }
}
