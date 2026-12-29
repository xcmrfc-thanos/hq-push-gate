package com.hqpush.biz.infrastructure.client;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.springframework.web.client.RestClient;

import java.net.URI;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.util.Map;

/**
 * ClickHouse HTTP 参数化查询 URI 构造与响应解析共享工具（统一 UTF-8 URL 编码全部 SQL 与参数值）。
 */
public final class ClickHouseQueries {

    private ClickHouseQueries() {
    }

    /** 构造 {@code /?query=...&param_k=v} 相对 URI，对 SQL、参数名与参数值均执行 UTF-8 URL 编码。 */
    public static URI buildUri(String sql, Map<String, Object> params) {
        StringBuilder qs = new StringBuilder("/?query=").append(encode(sql));
        if (params != null && !params.isEmpty()) {
            params.forEach((k, v) -> qs.append("&param_")
                    .append(encode(k))
                    .append('=')
                    .append(encode(String.valueOf(v))));
        }
        return URI.create(qs.toString());
    }

    /** 执行参数化 ClickHouse JSON 查询并返回 {@code data} 数组节点。 */
    public static JsonNode queryData(RestClient ck, ObjectMapper mapper, String sql, Map<String, Object> params) {
        String body = ck.get().uri(buildUri(sql, params)).retrieve().body(String.class);
        try {
            return mapper.readTree(body == null ? "[]" : body).path("data");
        } catch (Exception e) {
            throw new IllegalStateException("bad clickhouse response", e);
        }
    }

    private static String encode(String s) {
        return URLEncoder.encode(s, StandardCharsets.UTF_8);
    }
}
