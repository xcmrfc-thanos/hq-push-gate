package com.hqpush.biz.interfaces.filter;

import com.hqpush.biz.infrastructure.client.TraceContext;
import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import org.slf4j.MDC;
import org.springframework.stereotype.Component;
import org.springframework.web.filter.OncePerRequestFilter;

import java.io.IOException;

/**
 * 纯 W3C {@code traceparent} 链路追踪过滤器（参见 {@code docs/ops/observability/observability.md}）。
 *
 * <p>仅解析并回写标准 {@code traceparent} 头；非 hex 或全零的 {@code trace-id}/{@code parent-id}
 * 一律拒绝并重新生成合法随机链路，同时将 {@code trace_id}/{@code span_id}/{@code traceparent} 写入 MDC。</p>
 */
@Component
public class TraceFilter extends OncePerRequestFilter {

    @Override
    protected void doFilterInternal(HttpServletRequest request, HttpServletResponse response,
                                    FilterChain chain) throws ServletException, IOException {
        TraceContext.SpanContext ctx = TraceContext.fromInbound(
                request.getHeader(TraceContext.HEADER_TRACEPARENT));
        String tp = ctx.toTraceparent();
        MDC.put(TraceContext.MDC_TRACE_ID, ctx.traceId());
        MDC.put(TraceContext.MDC_SPAN_ID, ctx.spanId());
        MDC.put(TraceContext.MDC_TRACEPARENT, tp);
        response.setHeader(TraceContext.HEADER_TRACEPARENT, tp);
        try {
            chain.doFilter(request, response);
        } finally {
            MDC.remove(TraceContext.MDC_TRACE_ID);
            MDC.remove(TraceContext.MDC_SPAN_ID);
            MDC.remove(TraceContext.MDC_TRACEPARENT);
        }
    }
}
