package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AuthService;
import com.hqpush.biz.application.TokenService;
import com.hqpush.biz.domain.UserMapper;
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
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.ArgumentMatchers.eq;
import static org.mockito.Mockito.*;

class AuthControllerTest {

    @Test
    @SuppressWarnings("unchecked")
    void wsTicketStoresOneTimeTicketFor60s() {
        AuthService auth = mock(AuthService.class);
        UserMapper users = mock(UserMapper.class);
        TokenService tokens = mock(TokenService.class);
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> ops = mock(ValueOperations.class);
        when(tokens.verify("access-token", "access")).thenReturn("uid-1");
        when(redis.opsForValue()).thenReturn(ops);
        AuthController c = new AuthController(auth, users, tokens, "dev", redis);

        ResponseEntity<Map<String, Object>> resp = c.wsTicket("Bearer access-token");
        assertEquals(200, resp.getStatusCode().value());
        assertEquals(0, resp.getBody().get("code"));
        assertEquals("ok", resp.getBody().get("msg"));
        Map<String, Object> data = (Map<String, Object>) resp.getBody().get("data");
        String ticket = (String) data.get("ticket");
        assertTrue(ticket.startsWith("tk_"));
        assertEquals(35, ticket.length(), "tk_ + 16 random bytes hex");
        assertEquals(60, data.get("expires_in"));

        ArgumentCaptor<String> key = ArgumentCaptor.forClass(String.class);
        ArgumentCaptor<String> val = ArgumentCaptor.forClass(String.class);
        ArgumentCaptor<Duration> ttl = ArgumentCaptor.forClass(Duration.class);
        verify(ops).set(key.capture(), val.capture(), ttl.capture());
        assertEquals("open:ws:" + ticket, key.getValue());
        assertEquals("uid-1", val.getValue());
        assertEquals(Duration.ofSeconds(60), ttl.getValue());
    }

    @Test
    void wsTicketWithoutRedisReturns503() {
        AuthService auth = mock(AuthService.class);
        UserMapper users = mock(UserMapper.class);
        TokenService tokens = mock(TokenService.class);
        when(tokens.verify("access-token", "access")).thenReturn("uid-1");
        AuthController c = new AuthController(auth, users, tokens, "dev");
        ResponseEntity<Map<String, Object>> resp = c.wsTicket("Bearer access-token");
        assertEquals(503, resp.getStatusCode().value());
        assertEquals(50300, resp.getBody().get("code"));
    }

    @Test
    void wsTicketRejectsInvalidJwt() {
        AuthService auth = mock(AuthService.class);
        UserMapper users = mock(UserMapper.class);
        TokenService tokens = mock(TokenService.class);
        when(tokens.verify("bad", "access")).thenThrow(new IllegalArgumentException("bad token"));
        AuthController c = new AuthController(auth, users, tokens, "dev");
        assertThrows(AuthService.UnauthorizedException.class, () -> c.wsTicket("Bearer bad"));
    }

    @Test
    @SuppressWarnings("unchecked")
    void wsTicketRedisFailureReturns503() {
        AuthService auth = mock(AuthService.class);
        UserMapper users = mock(UserMapper.class);
        TokenService tokens = mock(TokenService.class);
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> ops = mock(ValueOperations.class);
        when(tokens.verify("access-token", "access")).thenReturn("uid-1");
        when(redis.opsForValue()).thenReturn(ops);
        doThrow(new RedisConnectionFailureException("down"))
                .when(ops).set(anyString(), anyString(), any(Duration.class));
        AuthController c = new AuthController(auth, users, tokens, "dev", redis);
        ResponseEntity<Map<String, Object>> resp = c.wsTicket("Bearer access-token");
        assertEquals(503, resp.getStatusCode().value());
        assertEquals(50300, resp.getBody().get("code"));
    }

    @Test
    void clientIpUsesXffWhenRemoteIsTrustedProxy() {
        HttpServletRequest req = mock(HttpServletRequest.class);
        when(req.getRemoteAddr()).thenReturn("127.0.0.1");
        when(req.getHeader("X-Forwarded-For")).thenReturn("203.0.113.5");
        assertEquals("203.0.113.5", AuthController.clientIp(req));
    }

    @Test
    void clientIpIgnoresSpoofedXffFromUntrustedRemote() {
        HttpServletRequest req = mock(HttpServletRequest.class);
        when(req.getRemoteAddr()).thenReturn("198.51.100.7");
        when(req.getHeader("X-Forwarded-For")).thenReturn("1.2.3.4");
        assertEquals("198.51.100.7", AuthController.clientIp(req));
    }

    @Test
    void clientIpWalksRightToLeftPastTrustedProxies() {
        HttpServletRequest req = mock(HttpServletRequest.class);
        when(req.getRemoteAddr()).thenReturn("127.0.0.1");
        when(req.getHeader("X-Forwarded-For")).thenReturn("1.2.3.4, 203.0.113.5, 10.0.0.8");
        assertEquals("203.0.113.5", AuthController.clientIp(req));
    }

    @Test
    void loginPassesTrustedClientIpToCaptchaVerifier() {
        AuthService auth = mock(AuthService.class);
        TokenService tokens = mock(TokenService.class);
        HttpServletRequest req = mock(HttpServletRequest.class);
        when(req.getRemoteAddr()).thenReturn("127.0.0.1");
        when(req.getHeader("X-Forwarded-For")).thenReturn("203.0.113.9");
        when(auth.login("alice", "secret1", "tok-1", "203.0.113.9"))
                .thenReturn(Map.of("user_id", "uid-1", "access_token", "a", "refresh_token", "r"));
        AuthController c = new AuthController(auth, tokens, "dev", null, AuthController.DEFAULT_TRUSTED_PROXIES);

        Map<String, Object> resp = c.login(Map.of(
                "username", "alice", "password", "secret1", "captcha_token", "tok-1"), req);
        assertEquals(0, resp.get("code"));
        verify(auth).login("alice", "secret1", "tok-1", "203.0.113.9");
    }
}
