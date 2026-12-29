package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.AuthService;
import com.hqpush.biz.interfaces.dto.AuthDtos;
import jakarta.servlet.http.HttpServletRequest;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;
import org.springframework.data.redis.RedisConnectionFailureException;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;
import org.springframework.http.ResponseEntity;

import java.time.Duration;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** AuthController 单测：单一 captchaToken、一次性 ws-ticket 与可信代理 IP 解析。 */
class AuthControllerTest {

    @Test
    @SuppressWarnings("unchecked")
    void wsTicketStoresOneTimeTicketAndHandlesRedisDown() {
        AuthService auth = mock(AuthService.class);
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> ops = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(ops);
        AuthController c = new AuthController(auth, redis, AuthController.DEFAULT_TRUSTED_PROXIES);

        ResponseEntity<Map<String, Object>> resp = c.wsTicket("uid-1");
        assertEquals(200, resp.getStatusCode().value());
        Map<String, Object> data = (Map<String, Object>) resp.getBody().get("data");
        String ticket = (String) data.get("ticket");
        assertTrue(ticket.startsWith("tk_"));
        assertEquals(60, data.get("expires_in"));

        ArgumentCaptor<String> key = ArgumentCaptor.forClass(String.class);
        verify(ops).set(key.capture(), eq("uid-1"), eq(Duration.ofSeconds(60)));
        assertEquals("open:ws:" + ticket, key.getValue());

        doThrow(new RedisConnectionFailureException("down"))
                .when(ops).set(anyString(), anyString(), any(Duration.class));
        assertEquals(503, c.wsTicket("uid-1").getStatusCode().value());
    }

    @Test
    void loginUsesCanonicalCaptchaTokenAndTrustedClientIp() {
        AuthService auth = mock(AuthService.class);
        HttpServletRequest req = mock(HttpServletRequest.class);
        when(req.getRemoteAddr()).thenReturn("127.0.0.1");
        when(req.getHeader("X-Forwarded-For")).thenReturn("1.2.3.4, 203.0.113.9, 10.0.0.8");
        when(auth.login("alice", "secret1", "tok-1", "203.0.113.9"))
                .thenReturn(Map.of("user_id", "uid-1", "access_token", "a", "refresh_token", "r"));

        AuthController c = new AuthController(auth, null, AuthController.DEFAULT_TRUSTED_PROXIES);
        Map<String, Object> resp = c.login(new AuthDtos.AuthRequest("alice", "secret1", "tok-1"), req);
        assertEquals(0, resp.get("code"));
        verify(auth).login("alice", "secret1", "tok-1", "203.0.113.9");
    }

    @Test
    void untrustedRemoteIgnoresSpoofedXff() {
        HttpServletRequest req = mock(HttpServletRequest.class);
        when(req.getRemoteAddr()).thenReturn("198.51.100.7");
        when(req.getHeader("X-Forwarded-For")).thenReturn("1.2.3.4");
        assertEquals("198.51.100.7", AuthController.clientIp(req));
    }
}
