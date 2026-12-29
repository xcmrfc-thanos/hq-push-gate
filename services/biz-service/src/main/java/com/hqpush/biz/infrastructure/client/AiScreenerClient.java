package com.hqpush.biz.infrastructure.client;

import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.client.JdkClientHttpRequestFactory;
import org.springframework.stereotype.Component;
import org.springframework.web.client.RestClient;

import java.net.http.HttpClient;
import java.time.Duration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * ai-query 选股服务客户端（POST {@code /api/v1/ai/screen}），基于 JDK 21 原生 {@code HttpClient}
 * 并出站透传标准 W3C {@code traceparent}。
 */
@Component
public class AiScreenerClient {

    private static final Duration DEFAULT_READ_TIMEOUT = Duration.ofSeconds(10);

    private final RestClient client;

    @Autowired
    public AiScreenerClient(HttpClient sharedHttpClient,
                            @Value("${hq.ai.url:http://127.0.0.1:23041}") String aiUrl) {
        this(aiUrl, OutboundHttpClients.requestFactory(sharedHttpClient, DEFAULT_READ_TIMEOUT));
    }

    AiScreenerClient(String aiUrl, Duration connectTimeout, Duration readTimeout) {
        this(aiUrl, OutboundHttpClients.requestFactory(connectTimeout, readTimeout));
    }

    private AiScreenerClient(String aiUrl, JdkClientHttpRequestFactory rf) {
        this.client = RestClient.builder()
                .requestFactory(rf)
                .baseUrl(aiUrl)
                .defaultHeader("Content-Type", "application/json")
                .requestInterceptor((req, body, exec) -> {
                    String tp = TraceContext.outboundTraceparent();
                    if (tp != null) {
                        req.getHeaders().set(TraceContext.HEADER_TRACEPARENT, tp);
                    }
                    return exec.execute(req, body);
                })
                .build();
    }

    public List<Map<String, Object>> screen(String market, Map<String, Object> condition,
                                            Map<String, Object> filters, String sortBy, int limit) {
        Map<String, Object> req = new LinkedHashMap<>();
        req.put("condition", condition);
        req.put("market", market);
        req.put("sort_by", sortBy);
        req.put("limit", limit);
        if (filters != null && !filters.isEmpty()) {
            req.put("filters", filters);
        }
        @SuppressWarnings("unchecked")
        Map<String, Object> resp = client.post()
                .uri("/api/v1/ai/screen")
                .header("Content-Type", "application/json")
                .body(req)
                .retrieve()
                .body(Map.class);
        if (resp == null || !Integer.valueOf(0).equals(resp.get("code"))) {
            throw new IllegalStateException("ai-query screen failed: " + resp);
        }
        @SuppressWarnings("unchecked")
        Map<String, Object> data = (Map<String, Object>) resp.get("data");
        if (data == null) {
            return List.of();
        }
        @SuppressWarnings("unchecked")
        List<Map<String, Object>> syms = (List<Map<String, Object>>) data.get("symbols");
        return syms == null ? List.of() : syms;
    }
}
