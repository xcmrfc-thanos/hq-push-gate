package com.hqpush.biz.application;

import com.hqpush.biz.interfaces.TraceFilter;
import org.slf4j.MDC;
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
 */
@Service
public class AlertProxyService {

    private final RestClient notify;

    public AlertProxyService(@Value("${hq.notify.url:http://localhost:8083}") String notifyUrl,
                             @Value("${hq.notify.token:dev-internal-token}") String token) {
        SimpleClientHttpRequestFactory rf = new SimpleClientHttpRequestFactory();
        rf.setConnectTimeout(3_000);
        rf.setReadTimeout(8_000);
        this.notify = RestClient.builder()
                .requestFactory(rf)
                .baseUrl(notifyUrl)
                .defaultHeader("X-Internal-Token", token)
                .requestInterceptor((req, body, exec) -> {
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
    @SuppressWarnings("unchecked")
    public Map<String, Object> testWebhook(String userId) {
        return notify.post()
                .uri("/internal/v1/hooks/test")
                .header("Content-Type", "application/json")
                .body(Map.of("user_id", userId))
                .exchange((req, res) -> {
                    Map<String, Object> body = res.bodyTo(Map.class);
                    return body == null ? Map.of("code", 50312, "msg", "empty notify response") : body;
                });
    }

    /** 策略雷达动态选股池 Hook 推送（POST /internal/v1/hooks/radar，docs/14 P2-3）。 */
    @SuppressWarnings("unchecked")
    public Map<String, Object> pushRadarHook(Map<String, Object> payload) {
        return notify.post()
                .uri("/internal/v1/hooks/radar")
                .header("Content-Type", "application/json")
                .body(payload)
                .exchange((req, res) -> {
                    Map<String, Object> body = res.bodyTo(Map.class);
                    return body == null ? Map.of("code", 50312, "msg", "empty notify response") : body;
                });
    }

    /** 账号数据导出：代理 notify /internal/v1/users/:uid/export（docs/ops/user-data.md）。 */
    @SuppressWarnings("unchecked")
    public Map<String, Object> exportUserData(String userId) {
        Map<String, Object> resp = notify.get()
                .uri("/internal/v1/users/{uid}/export", userId)
                .retrieve()
                .body(Map.class);
        return unwrapData(resp, "export user data");
    }

    /** 账号注销清理：代理 notify DELETE /internal/v1/users/:uid/data（幂等）。 */
    @SuppressWarnings("unchecked")
    public Map<String, Object> deleteUserData(String userId) {
        Map<String, Object> resp = notify.delete()
                .uri("/internal/v1/users/{uid}/data", userId)
                .retrieve()
                .body(Map.class);
        return unwrapData(resp, "delete user data");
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

    /** 自定义多端点连通性测试（POST /internal/v1/hooks/endpoint-test，docs/14 P3-1）。 */
    @SuppressWarnings("unchecked")
    public Map<String, Object> testEndpoint(Map<String, Object> payload) {
        return notify.post()
                .uri("/internal/v1/hooks/endpoint-test")
                .header("Content-Type", "application/json")
                .body(payload)
                .exchange((req, res) -> {
                    Map<String, Object> body = res.bodyTo(Map.class);
                    return body == null ? Map.of("code", 50312, "msg", "empty notify response") : body;
                });
    }
}
