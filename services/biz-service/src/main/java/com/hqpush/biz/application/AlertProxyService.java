package com.hqpush.biz.application;

import com.hqpush.biz.interfaces.TraceFilter;
import org.slf4j.MDC;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.client.SimpleClientHttpRequestFactory;
import org.springframework.stereotype.Service;
import org.springframework.web.client.RestClient;
import org.springframework.web.client.RestClientException;

import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;

/**
 * 告警补拉与 ACK：代理 notify 内部 API（docs/07 §6 投递流程）。
 * 服务端保证 72h 保留窗口内不丢，客户端经 cursor 补拉并按 delivery_id 去重。
 * trace_id 由 TraceFilter 写入 MDC，此处透传给 notify。
 *
 * 内部令牌统一由 {@link InternalTokenService} 出站（支持双令牌轮换）；
 * 上游 notify 4xx/5xx 不再包装为 HTTP 200，分别映射为语义 400 / 依赖不可用 503。
 */
@Service
public class AlertProxyService {

    private final RestClient notify;

    @Autowired
    public AlertProxyService(@Value("${hq.notify.url:http://localhost:8083}") String notifyUrl,
                             InternalTokenService internalTokens) {
        this.notify = buildClient(notifyUrl, internalTokens);
    }

    /** 兼容旧构造（直接传共享令牌明文；等价于单令牌 InternalTokenService）。 */
    public AlertProxyService(String notifyUrl, String token) {
        this(notifyUrl, new InternalTokenService(token, "", "dev"));
    }

    private static RestClient buildClient(String notifyUrl, InternalTokenService internalTokens) {
        if (internalTokens == null) {
            throw new IllegalArgumentException("internal token service required");
        }
        SimpleClientHttpRequestFactory rf = new SimpleClientHttpRequestFactory();
        rf.setConnectTimeout(3_000);
        rf.setReadTimeout(8_000);
        return RestClient.builder()
                .requestFactory(rf)
                .baseUrl(notifyUrl)
                .requestInterceptor((req, body, exec) -> {
                    // 每次请求读取当前令牌，支持双令牌轮换后新请求立即切换
                    req.getHeaders().set("X-Internal-Token", internalTokens.current());
                    String traceId = MDC.get(TraceFilter.MDC_KEY);
                    if (traceId != null && !traceId.isBlank()) {
                        req.getHeaders().set(TraceFilter.HEADER, traceId);
                    }
                    return exec.execute(req, body);
                })
                .build();
    }

    @SuppressWarnings("unchecked")
    public Map<String, Object> pull(String userId, long cursor, int limit) {
        try {
            return notify.get()
                    .uri(b -> b.path("/internal/alerts")
                            .queryParam("user_id", userId)
                            .queryParam("cursor", cursor)
                            .queryParam("limit", limit)
                            .build())
                    .exchange((req, res) -> {
                        Map<String, Object> body = res.bodyTo(Map.class);
                        int status = res.getStatusCode().value();
                        if (res.getStatusCode().is5xxServerError()) {
                            throw new PrivacyDependencyException(
                                    "notify pull unavailable (" + status + "): " + downstreamMsg(body), null);
                        }
                        if (res.getStatusCode().is4xxClientError()) {
                            throw new IllegalArgumentException("notify rejected alert pull: " + downstreamMsg(body));
                        }
                        if (body == null) {
                            throw new PrivacyDependencyException("empty notify pull response", null);
                        }
                        return body;
                    });
        } catch (RestClientException e) {
            throw new PrivacyDependencyException("notify pull unavailable", e);
        }
    }

    @SuppressWarnings("unchecked")
    public boolean ack(String userId, String deliveryId) {
        Map<String, Object> resp;
        try {
            resp = notify.post()
                    .uri("/internal/alerts/ack")
                    .header("Content-Type", "application/json")
                    .body(Map.of("delivery_id", deliveryId == null ? "" : deliveryId, "user_id", userId))
                    .exchange((req, res) -> {
                        Map<String, Object> body = res.bodyTo(Map.class);
                        int status = res.getStatusCode().value();
                        if (res.getStatusCode().is5xxServerError()) {
                            throw new PrivacyDependencyException(
                                    "notify ack unavailable (" + status + "): " + downstreamMsg(body), null);
                        }
                        if (res.getStatusCode().is4xxClientError()) {
                            throw new IllegalArgumentException("notify rejected alert ack: " + downstreamMsg(body));
                        }
                        return body == null ? Collections.<String, Object>emptyMap() : body;
                    });
        } catch (RestClientException e) {
            throw new PrivacyDependencyException("notify ack unavailable", e);
        }
        Object code = resp.get("code");
        return code instanceof Number n && n.intValue() == 0;
    }

    private static String downstreamMsg(Map<String, Object> body) {
        if (body != null) {
            Object msg = body.get("msg");
            if (msg != null && !msg.toString().isBlank()) {
                return msg.toString();
            }
            Object code = body.get("code");
            if (code != null) {
                return "code=" + code;
            }
        }
        return "empty response";
    }

    /** 触发一次带 v2 签名的 Webhook 连通性测试（POST /internal/v1/hooks/test，docs/14 P1-4）。 */
    public Map<String, Object> testWebhook(String userId) {
        return postInternal("/internal/v1/hooks/test", Map.of("user_id", userId), "webhook test");
    }

    /** 策略雷达动态选股池 Hook 推送（POST /internal/v1/hooks/radar，docs/14 P2-3）。 */
    public Map<String, Object> pushRadarHook(Map<String, Object> payload) {
        return postInternal("/internal/v1/hooks/radar", payload, "radar hook push");
    }

    /** 自定义多端点连通性测试（POST /internal/v1/hooks/endpoint-test，docs/14 P3-1）。 */
    public Map<String, Object> testEndpoint(Map<String, Object> payload) {
        return postInternal("/internal/v1/hooks/endpoint-test", payload, "endpoint test");
    }

    /** notify 内部 hook 端点：上游 4xx -> 400，5xx/空响应 -> 503，禁止 HTTP 200 包装 50312。 */
    @SuppressWarnings("unchecked")
    private Map<String, Object> postInternal(String path, Object payload, String op) {
        try {
            return notify.post()
                    .uri(path)
                    .header("Content-Type", "application/json")
                    .body(payload)
                    .exchange((req, res) -> {
                        Map<String, Object> body = res.bodyTo(Map.class);
                        int status = res.getStatusCode().value();
                        if (res.getStatusCode().is5xxServerError()) {
                            throw new PrivacyDependencyException(
                                    "notify " + op + " unavailable (" + status + "): " + downstreamMsg(body), null);
                        }
                        if (res.getStatusCode().is4xxClientError()) {
                            throw new IllegalArgumentException("notify rejected " + op + ": " + downstreamMsg(body));
                        }
                        if (!res.getStatusCode().is2xxSuccessful()) {
                            throw new PrivacyDependencyException(
                                    "notify " + op + " unexpected status (" + status + "): " + downstreamMsg(body), null);
                        }
                        if (body == null) {
                            throw new PrivacyDependencyException("empty notify " + op + " response", null);
                        }
                        return body;
                    });
        } catch (RestClientException e) {
            throw new PrivacyDependencyException("notify " + op + " unavailable", e);
        }
    }

    /** 账号数据导出：代理 notify /internal/v1/users/:uid/export（docs/ops/user-data.md）。 */
    @SuppressWarnings("unchecked")
    public Map<String, Object> exportUserData(String userId) {
        try {
            return notify.get()
                    .uri("/internal/v1/users/{uid}/export", userId)
                    .exchange((req, res) -> {
                        Map<String, Object> body = res.bodyTo(Map.class);
                        int status = res.getStatusCode().value();
                        if (res.getStatusCode().is5xxServerError()) {
                            throw new PrivacyDependencyException(
                                    "notify export user data unavailable (" + status + "): " + downstreamMsg(body), null);
                        }
                        if (res.getStatusCode().is4xxClientError()) {
                            throw new IllegalArgumentException("notify rejected export user data: " + downstreamMsg(body));
                        }
                        return unwrapData(body, "export user data");
                    });
        } catch (RestClientException e) {
            throw new PrivacyDependencyException("notify export user data unavailable", e);
        }
    }

    /** 账号注销清理：代理 notify DELETE /internal/v1/users/:uid/data（幂等）。 */
    @SuppressWarnings("unchecked")
    public Map<String, Object> deleteUserData(String userId) {
        try {
            return notify.delete()
                    .uri("/internal/v1/users/{uid}/data", userId)
                    .exchange((req, res) -> {
                        Map<String, Object> body = res.bodyTo(Map.class);
                        int status = res.getStatusCode().value();
                        if (res.getStatusCode().is5xxServerError()) {
                            throw new PrivacyDependencyException(
                                    "notify delete user data unavailable (" + status + "): " + downstreamMsg(body), null);
                        }
                        if (res.getStatusCode().is4xxClientError()) {
                            throw new IllegalArgumentException("notify rejected delete user data: " + downstreamMsg(body));
                        }
                        return unwrapData(body, "delete user data");
                    });
        } catch (RestClientException e) {
            throw new PrivacyDependencyException("notify delete user data unavailable", e);
        }
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> unwrapData(Map<String, Object> resp, String op) {
        if (resp == null) {
            throw new IllegalStateException("empty notify response for " + op);
        }
        Object code = resp.get("code");
        if (!(code instanceof Number n) || n.intValue() != 0) {
            throw new IllegalStateException("notify " + op + " failed: " + resp.get("msg"));
        }
        Object data = resp.get("data");
        if (data instanceof Map<?, ?> m) {
            Map<String, Object> out = new LinkedHashMap<>();
            m.forEach((k, v) -> out.put(String.valueOf(k), v));
            return out;
        }
        return Map.of();
    }
}
