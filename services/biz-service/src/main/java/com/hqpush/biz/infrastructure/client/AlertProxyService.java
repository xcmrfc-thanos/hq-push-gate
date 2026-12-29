package com.hqpush.biz.infrastructure.client;

import com.hqpush.biz.application.exception.DependencyUnavailableException;
import com.hqpush.biz.infrastructure.security.InternalTokenService;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.client.JdkClientHttpRequestFactory;
import org.springframework.stereotype.Component;
import org.springframework.web.client.RestClient;
import org.springframework.web.client.RestClientException;

import java.net.http.HttpClient;
import java.time.Duration;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Objects;

/**
 * notify 内部 API 代理客户端（告警补拉/ACK、雷达 Hook 投递、端点连通性测试与用户数据合规导出/清理）。
 *
 * <p>基于 JDK 21 原生 {@code HttpClient}（支持 HTTP/2 与中断取消），出站统一携带
 * {@code X-Internal-Token} 与标准 W3C {@code traceparent} 链路头。</p>
 */
@Component
public class AlertProxyService {

    private static final Duration DEFAULT_READ_TIMEOUT = Duration.ofSeconds(8);

    private final RestClient notify;

    @Autowired
    public AlertProxyService(HttpClient sharedHttpClient,
                             @Value("${hq.notify.url:http://127.0.0.1:23023}") String notifyUrl,
                             InternalTokenService internalTokens) {
        this(notifyUrl, internalTokens, OutboundHttpClients.requestFactory(sharedHttpClient, DEFAULT_READ_TIMEOUT));
    }

    AlertProxyService(String notifyUrl, InternalTokenService internalTokens,
                      Duration connectTimeout, Duration readTimeout) {
        this(notifyUrl, internalTokens, OutboundHttpClients.requestFactory(connectTimeout, readTimeout));
    }

    private AlertProxyService(String notifyUrl, InternalTokenService internalTokens,
                              JdkClientHttpRequestFactory rf) {
        Objects.requireNonNull(internalTokens, "internalTokens");
        this.notify = RestClient.builder()
                .requestFactory(rf)
                .baseUrl(notifyUrl)
                .requestInterceptor((req, body, exec) -> {
                    req.getHeaders().set("X-Internal-Token", internalTokens.current());
                    String tp = TraceContext.outboundTraceparent();
                    if (tp != null) {
                        req.getHeaders().set(TraceContext.HEADER_TRACEPARENT, tp);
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
                            throw new DependencyUnavailableException(
                                    "notify pull unavailable (" + status + "): " + downstreamMsg(body));
                        }
                        if (res.getStatusCode().is4xxClientError()) {
                            throw new IllegalArgumentException("notify rejected alert pull: " + downstreamMsg(body));
                        }
                        if (body == null) {
                            throw new DependencyUnavailableException("empty notify pull response");
                        }
                        return body;
                    });
        } catch (RestClientException e) {
            throw new DependencyUnavailableException("notify pull unavailable", e);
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
                            throw new DependencyUnavailableException(
                                    "notify ack unavailable (" + status + "): " + downstreamMsg(body));
                        }
                        if (res.getStatusCode().is4xxClientError()) {
                            throw new IllegalArgumentException("notify rejected alert ack: " + downstreamMsg(body));
                        }
                        return body == null ? Collections.<String, Object>emptyMap() : body;
                    });
        } catch (RestClientException e) {
            throw new DependencyUnavailableException("notify ack unavailable", e);
        }
        Object code = resp.get("code");
        return code instanceof Number n && n.intValue() == 0;
    }

    /** 策略雷达动态选股池 Hook 推送（POST {@code /internal/v1/hooks/radar}）。 */
    public Map<String, Object> pushRadarHook(Map<String, Object> payload) {
        return postInternal("/internal/v1/hooks/radar", payload, "radar hook push");
    }

    /** 自定义多端点连通性测试（POST {@code /internal/v1/hooks/endpoint-test}）。 */
    public Map<String, Object> testEndpoint(Map<String, Object> payload) {
        return postInternal("/internal/v1/hooks/endpoint-test", payload, "endpoint test");
    }

    /** 账号数据导出代理（GET {@code /internal/v1/users/{uid}/export}）。 */
    @SuppressWarnings("unchecked")
    public Map<String, Object> exportUserData(String userId) {
        try {
            return notify.get()
                    .uri("/internal/v1/users/{uid}/export", userId)
                    .exchange((req, res) -> {
                        Map<String, Object> body = res.bodyTo(Map.class);
                        int status = res.getStatusCode().value();
                        if (res.getStatusCode().is5xxServerError()) {
                            throw new DependencyUnavailableException(
                                    "notify export user data unavailable (" + status + "): " + downstreamMsg(body));
                        }
                        if (res.getStatusCode().is4xxClientError()) {
                            throw new IllegalArgumentException(
                                    "notify rejected export user data: " + downstreamMsg(body));
                        }
                        return unwrapData(body, "export user data");
                    });
        } catch (RestClientException e) {
            throw new DependencyUnavailableException("notify export user data unavailable", e);
        }
    }

    /** 账号注销数据清理代理（DELETE {@code /internal/v1/users/{uid}/data}，幂等）。 */
    @SuppressWarnings("unchecked")
    public Map<String, Object> deleteUserData(String userId) {
        try {
            return notify.delete()
                    .uri("/internal/v1/users/{uid}/data", userId)
                    .exchange((req, res) -> {
                        Map<String, Object> body = res.bodyTo(Map.class);
                        int status = res.getStatusCode().value();
                        if (res.getStatusCode().is5xxServerError()) {
                            throw new DependencyUnavailableException(
                                    "notify delete user data unavailable (" + status + "): " + downstreamMsg(body));
                        }
                        if (res.getStatusCode().is4xxClientError()) {
                            throw new IllegalArgumentException(
                                    "notify rejected delete user data: " + downstreamMsg(body));
                        }
                        return unwrapData(body, "delete user data");
                    });
        } catch (RestClientException e) {
            throw new DependencyUnavailableException("notify delete user data unavailable", e);
        }
    }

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
                            throw new DependencyUnavailableException(
                                    "notify " + op + " unavailable (" + status + "): " + downstreamMsg(body));
                        }
                        if (res.getStatusCode().is4xxClientError()) {
                            throw new IllegalArgumentException("notify rejected " + op + ": " + downstreamMsg(body));
                        }
                        if (!res.getStatusCode().is2xxSuccessful() || body == null) {
                            throw new DependencyUnavailableException(
                                    "notify " + op + " unexpected status (" + status + "): " + downstreamMsg(body));
                        }
                        return body;
                    });
        } catch (RestClientException e) {
            throw new DependencyUnavailableException("notify " + op + " unavailable", e);
        }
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
