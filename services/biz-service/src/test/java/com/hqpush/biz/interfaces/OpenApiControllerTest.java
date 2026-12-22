package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.OpenApiException;
import com.hqpush.biz.application.OpenApiVerifier;
import com.hqpush.biz.application.SubscribeService;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.AlertRuleMapper;
import com.hqpush.biz.domain.DeveloperConfig;
import jakarta.servlet.ReadListener;
import jakarta.servlet.ServletInputStream;
import jakarta.servlet.http.HttpServletRequest;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.http.MediaType;
import org.springframework.http.ResponseEntity;

import java.io.ByteArrayInputStream;
import java.nio.charset.StandardCharsets;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** 开放面请求体单次读取：验签与业务处理共享同一 rawBody，且异常路径仍记录用量。 */
class OpenApiControllerTest {

    private static final String BODY = "{\"stockCode\":\"600519\",\"riseThreshold\":0.05,\"channelPrefer\":\"email\"}";

    static class OneShotServletInputStream extends ServletInputStream {
        private final ByteArrayInputStream in;

        OneShotServletInputStream(String body) {
            this.in = new ByteArrayInputStream(body.getBytes(StandardCharsets.UTF_8));
        }

        @Override
        public int read() {
            return in.read();
        }

        @Override
        public boolean isFinished() {
            return in.available() == 0;
        }

        @Override
        public boolean isReady() {
            return true;
        }

        @Override
        public void setReadListener(ReadListener readListener) {
        }
    }

    private HttpServletRequest request(ServletInputStream oneShot) throws Exception {
        HttpServletRequest req = mock(HttpServletRequest.class);
        when(req.getMethod()).thenReturn("POST");
        when(req.getRequestURI()).thenReturn("/open/v1/alarm/subscribe");
        when(req.getQueryString()).thenReturn(null);
        when(req.getHeader("X-Access-Key")).thenReturn("ak_test");
        when(req.getHeader("X-Timestamp")).thenReturn("1788600000000");
        when(req.getHeader("X-Nonce")).thenReturn("n1");
        when(req.getHeader("X-Signature")).thenReturn("sig");
        when(req.getInputStream()).thenReturn(oneShot);
        return req;
    }

    private DeveloperConfig dev() {
        DeveloperConfig dev = new DeveloperConfig();
        dev.setUserId("uid-1");
        dev.setAccessKey("ak_test");
        dev.setAppSecret("v1:k1:cipher");
        dev.setPushMode("ws");
        dev.setHookUrl("");
        return dev;
    }

    @Test
    void subscribeSeesFullJsonBodyAfterVerify() throws Exception {
        OpenApiVerifier verifier = mock(OpenApiVerifier.class);
        AlertRuleMapper mapper = mock(AlertRuleMapper.class);
        SubscribeService subscribe = mock(SubscribeService.class);
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        OpenApiController controller = new OpenApiController(verifier, mapper, subscribe, redis);

        when(verifier.verify(eq("POST"), eq("/open/v1/alarm/subscribe"), nullable(String.class),
                eq(BODY), eq("ak_test"), eq("1788600000000"), eq("n1"), eq("sig"))).thenReturn(dev());
        AlertRule r = new AlertRule();
        r.setId("rule-9");
        r.setSubscribeKey("sub-9");
        r.setSymbol("600519");
        r.setRuleType("PCT_CHANGE");
        when(subscribe.subscribe(eq("uid-1"), eq("600519"), eq(0.05), isNull(), eq("email"))).thenReturn(r);

        ResponseEntity<Map<String, Object>> resp = controller.subscribe(
                request(new OneShotServletInputStream(BODY)));

        assertEquals(200, resp.getStatusCode().value());
        assertEquals(0, resp.getBody().get("code"));
        verify(verifier).verify(eq("POST"), eq("/open/v1/alarm/subscribe"), nullable(String.class),
                eq(BODY), eq("ak_test"), eq("1788600000000"), eq("n1"), eq("sig"));
        verify(subscribe).subscribe(eq("uid-1"), eq("600519"), eq(0.05), isNull(), eq("email"));
        verify(verifier).recordUsage(eq("ak_test"), eq("/open/v1/alarm/subscribe"), eq(200), anyLong());
    }

    @Test
    void wrapRecordsUsageOnSubscribeExceptionAndRethrows() throws Exception {
        OpenApiVerifier verifier = mock(OpenApiVerifier.class);
        AlertRuleMapper mapper = mock(AlertRuleMapper.class);
        SubscribeService subscribe = mock(SubscribeService.class);
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        OpenApiController controller = new OpenApiController(verifier, mapper, subscribe, redis);

        when(verifier.verify(anyString(), anyString(), nullable(String.class), eq(BODY),
                anyString(), anyString(), anyString(), anyString())).thenReturn(dev());
        when(subscribe.subscribe(anyString(), anyString(), any(), any(), any()))
                .thenThrow(new SubscribeService.QuotaExceededException("quota"));

        assertThrows(SubscribeService.QuotaExceededException.class,
                () -> controller.subscribe(request(new OneShotServletInputStream(BODY))));
        verify(verifier).recordUsage(eq("ak_test"), eq("/open/v1/alarm/subscribe"), eq(429), anyLong());
    }

    @Test
    void openApi429ReturnsRetryAfterHeaderWithoutImmutableHeadersFailure() throws Exception {
        OpenApiVerifier verifier = mock(OpenApiVerifier.class);
        AlertRuleMapper mapper = mock(AlertRuleMapper.class);
        SubscribeService subscribe = mock(SubscribeService.class);
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        OpenApiController controller = new OpenApiController(verifier, mapper, subscribe, redis);

        when(verifier.verify(anyString(), anyString(), nullable(String.class), eq(BODY),
                anyString(), anyString(), anyString(), anyString()))
                .thenThrow(new OpenApiException(42901, 429, "too many requests", 7));

        ResponseEntity<Map<String, Object>> resp = controller.subscribe(
                request(new OneShotServletInputStream(BODY)));

        assertEquals(429, resp.getStatusCode().value());
        assertEquals("7", resp.getHeaders().getFirst("Retry-After"));
        assertEquals(MediaType.APPLICATION_JSON, resp.getHeaders().getContentType());
        assertNotNull(resp.getBody());
        assertEquals(42901, resp.getBody().get("code"));
        assertEquals("too many requests", resp.getBody().get("msg"));
        verify(verifier).recordUsage(eq("ak_test"), eq("/open/v1/alarm/subscribe"), eq(429), anyLong());
    }

    @Test
    void openApiErrorWithoutRetryAfterOmitsHeader() throws Exception {
        OpenApiVerifier verifier = mock(OpenApiVerifier.class);
        AlertRuleMapper mapper = mock(AlertRuleMapper.class);
        SubscribeService subscribe = mock(SubscribeService.class);
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        OpenApiController controller = new OpenApiController(verifier, mapper, subscribe, redis);

        when(verifier.verify(anyString(), anyString(), nullable(String.class), eq(BODY),
                anyString(), anyString(), anyString(), anyString()))
                .thenThrow(new OpenApiException(40104, 401, "invalid signature"));

        ResponseEntity<Map<String, Object>> resp = controller.subscribe(
                request(new OneShotServletInputStream(BODY)));

        assertEquals(401, resp.getStatusCode().value());
        assertNull(resp.getHeaders().getFirst("Retry-After"));
        assertEquals(40104, resp.getBody().get("code"));
    }
}
