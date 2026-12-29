package com.hqpush.biz.interfaces.controller;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.SubscribeService;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.OpenApiException;
import com.hqpush.biz.application.exception.QuotaExceededException;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.DeveloperConfig;
import com.hqpush.biz.infrastructure.security.OpenApiVerifier;
import jakarta.servlet.ReadListener;
import jakarta.servlet.ServletInputStream;
import jakarta.servlet.http.HttpServletRequest;
import org.junit.jupiter.api.Test;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;
import org.springframework.http.MediaType;
import org.springframework.http.ResponseEntity;

import java.io.ByteArrayInputStream;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** OpenApiController 单测：规范结构化订阅、拒绝旧阈值糖衣、单次读体与计量留痕。 */
class OpenApiControllerTest {

    private static final String CANONICAL_BODY =
            "{\"symbol\":\"00700\",\"market\":\"HK\",\"ruleType\":\"PRICE_ABOVE\","
                    + "\"condition\":{\"threshold\":400},\"endpointIds\":[\"ep-1\"],\"channelPrefer\":\"wecom\"}";

    static class OneShotStream extends ServletInputStream {
        private final ByteArrayInputStream in;

        OneShotStream(String body) {
            this.in = new ByteArrayInputStream(body.getBytes(StandardCharsets.UTF_8));
        }

        @Override public int read() { return in.read(); }
        @Override public boolean isFinished() { return in.available() == 0; }
        @Override public boolean isReady() { return true; }
        @Override public void setReadListener(ReadListener readListener) {}
    }

    private HttpServletRequest request(String uri, String body) throws Exception {
        HttpServletRequest req = mock(HttpServletRequest.class);
        when(req.getMethod()).thenReturn("POST");
        when(req.getRequestURI()).thenReturn(uri);
        when(req.getHeader("X-Access-Key")).thenReturn("ak_test");
        when(req.getHeader("X-Timestamp")).thenReturn("1788600000000");
        when(req.getHeader("X-Nonce")).thenReturn("n1");
        when(req.getHeader("X-Signature")).thenReturn("sig");
        when(req.getInputStream()).thenReturn(new OneShotStream(body));
        return req;
    }

    private DeveloperConfig dev() {
        DeveloperConfig dev = new DeveloperConfig();
        dev.setUserId("uid-1");
        dev.setAccessKey("ak_test");
        dev.setAppSecret("v1:k1:cipher");
        dev.setPushMode("ws");
        return dev;
    }

    @Test
    @SuppressWarnings("unchecked")
    void wsTicketAndCanonicalSubscribeWorkAndRecordUsage() throws Exception {
        OpenApiVerifier verifier = mock(OpenApiVerifier.class);
        SubscribeService subscribe = mock(SubscribeService.class);
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> ops = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(ops);
        when(verifier.verify(anyString(), anyString(), any(), anyString(), anyString(), anyString(), anyString(), anyString()))
                .thenReturn(dev());

        OpenApiController c = new OpenApiController(verifier, subscribe, redis, new ObjectMapper());
        ResponseEntity<Map<String, Object>> tkResp = c.wsTicket(request("/open/v1/ws-ticket", ""));
        assertEquals(200, tkResp.getStatusCode().value());
        Map<String, Object> tkData = (Map<String, Object>) tkResp.getBody().get("data");
        assertTrue(String.valueOf(tkData.get("ticket")).startsWith("tk_"));
        verify(ops).set(startsWith("open:ws:tk_"), eq("uid-1"), eq(Duration.ofSeconds(60)));

        AlertRule r = new AlertRule();
        r.setId("rule-9");
        r.setSubscribeKey("sub-9");
        r.setSymbol("00700");
        r.setRuleType("PRICE_ABOVE");
        when(subscribe.subscribe("uid-1", "HK", "00700", "PRICE_ABOVE",
                "{\"threshold\":400}", null, "wecom", List.of("ep-1"))).thenReturn(r);

        ResponseEntity<Map<String, Object>> subResp = c.subscribe(request("/open/v1/alarm/subscribe", CANONICAL_BODY));
        assertEquals(200, subResp.getStatusCode().value());
        verify(verifier).recordUsage(eq("ak_test"), eq("/open/v1/alarm/subscribe"), eq(200), anyLong());
    }

    @Test
    void rejectsLegacyThresholdSugarAndRecordsErrorsWithRetryAfter() throws Exception {
        OpenApiVerifier verifier = mock(OpenApiVerifier.class);
        SubscribeService subscribe = mock(SubscribeService.class);
        OpenApiController c = new OpenApiController(verifier, subscribe, mock(StringRedisTemplate.class), new ObjectMapper());

        when(verifier.verify(anyString(), anyString(), any(), anyString(), anyString(), anyString(), anyString(), anyString()))
                .thenReturn(dev());
        String legacyBody = "{\"stockCode\":\"600519\",\"riseThreshold\":0.05}";
        assertThrows(BadRequestException.class, () -> c.subscribe(request("/open/v1/alarm/subscribe", legacyBody)));
        verify(verifier).recordUsage(eq("ak_test"), eq("/open/v1/alarm/subscribe"), eq(400), anyLong());

        when(subscribe.subscribe(anyString(), any(), anyString(), anyString(), anyString(), any(), any(), any()))
                .thenThrow(new QuotaExceededException("quota"));
        assertThrows(QuotaExceededException.class, () -> c.subscribe(request("/open/v1/alarm/subscribe", CANONICAL_BODY)));
        verify(verifier).recordUsage(eq("ak_test"), eq("/open/v1/alarm/subscribe"), eq(429), anyLong());

        when(verifier.verify(anyString(), anyString(), any(), anyString(), anyString(), anyString(), anyString(), anyString()))
                .thenThrow(new OpenApiException(42901, 429, "too many", 7));
        ResponseEntity<Map<String, Object>> rlResp = c.subscribe(request("/open/v1/alarm/subscribe", CANONICAL_BODY));
        assertEquals(429, rlResp.getStatusCode().value());
        assertEquals("7", rlResp.getHeaders().getFirst("Retry-After"));
        assertEquals(MediaType.APPLICATION_JSON, rlResp.getHeaders().getContentType());
    }
}
