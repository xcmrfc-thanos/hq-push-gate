package com.hqpush.biz.application.radar;

import com.hqpush.biz.interfaces.TraceFilter;
import org.slf4j.MDC;
import org.springframework.http.client.SimpleClientHttpRequestFactory;
import org.springframework.web.client.RestClient;

import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * ai-query /api/v1/ai/screen 客户端：封装选股请求并透传链路 X-Trace-Id（MDC trace_id）。
 */
public class AiScreenerClient {

    private final RestClient client;

    public AiScreenerClient(String aiUrl) {
        SimpleClientHttpRequestFactory rf = new SimpleClientHttpRequestFactory();
        rf.setConnectTimeout(3_000);
        rf.setReadTimeout(10_000);
        this.client = RestClient.builder()
                .requestFactory(rf)
                .baseUrl(aiUrl)
                .defaultHeader("Content-Type", "application/json")
                .requestInterceptor((req, body, exec) -> {
                    String traceId = MDC.get(TraceFilter.MDC_KEY);
                    if (traceId != null && !traceId.isBlank()) {
                        req.getHeaders().set(TraceFilter.HEADER, traceId);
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
