package com.hqpush.biz.interfaces;

import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import org.slf4j.MDC;
import org.springframework.stereotype.Component;
import org.springframework.web.filter.OncePerRequestFilter;

import java.io.IOException;
import java.util.UUID;

/**
 * trace_id 贯穿 HTTP 链路（docs/08 §7.1.3 U1 / ADR-045）：
 * 读取上游 X-Trace-Id 或 W3C traceparent（APISIX/hq-gateway）或生成，写入 MDC（日志自动携带）
 * 与响应头（X-Trace-Id + traceparent），下游调用由 AlertProxyService 从 MDC 取出继续传播。
 */
@Component
public class TraceFilter extends OncePerRequestFilter {

    public static final String HEADER = "X-Trace-Id";
    public static final String TRACEPARENT = "traceparent";
    public static final String MDC_KEY = "trace_id";

    @Override
    protected void doFilterInternal(HttpServletRequest request, HttpServletResponse response,
                                    FilterChain chain) throws ServletException, IOException {
        String traceId = request.getHeader(HEADER);
        if (traceId == null || traceId.isBlank()) {
            traceId = traceIdFromTraceparent(request.getHeader(TRACEPARENT));
        }
        if (traceId == null || traceId.isBlank()) {
            traceId = UUID.randomUUID().toString().replace("-", "").substring(0, 16);
        }
        MDC.put(MDC_KEY, traceId);
        response.setHeader(HEADER, traceId);
        response.setHeader(TRACEPARENT, traceparent(traceId));
        try {
            chain.doFilter(request, response);
        } finally {
            MDC.remove(MDC_KEY); // 线程复用防串号
        }
    }

    /** 解析 W3C traceparent 的 32 位 trace-id；非法返回 null。 */
    static String traceIdFromTraceparent(String value) {
        if (value == null) {
            return null;
        }
        String[] parts = value.trim().split("-");
        if (parts.length != 4 || !parts[1].matches("[0-9a-fA-F]{32}")) {
            return null;
        }
        return parts[1].toLowerCase();
    }

    /** 生成 W3C traceparent（trace-id 归一化为 32 位 hex，span-id 随机 16 位 hex）。 */
    static String traceparent(String traceId) {
        StringBuilder hex = new StringBuilder();
        for (char c : traceId.toLowerCase().toCharArray()) {
            if ((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
                hex.append(c);
                if (hex.length() == 32) {
                    break;
                }
            }
        }
        while (hex.length() < 32) {
            hex.insert(0, '0');
        }
        String span = UUID.randomUUID().toString().replace("-", "").substring(0, 16);
        return "00-" + hex + "-" + span + "-01";
    }
}
