package com.hqpush.biz.interfaces.filter;

import com.hqpush.biz.infrastructure.client.TraceContext;
import jakarta.servlet.FilterChain;
import org.junit.jupiter.api.Test;
import org.slf4j.MDC;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.mock.web.MockHttpServletResponse;

import java.util.concurrent.atomic.AtomicReference;

import static org.junit.jupiter.api.Assertions.*;

/** TraceFilter 单测：纯 W3C traceparent，拒绝 X-Trace-Id 与非 hex/全零 trace-id/parent-id。 */
class TraceFilterTest {

    @Test
    void preservesValidInboundTraceIdAndNeverEmitsXTraceId() throws Exception {
        TraceFilter filter = new TraceFilter();
        MockHttpServletRequest req = new MockHttpServletRequest();
        String validTraceId = "4bf92f3577b34da6a3ce929d0e0e4736";
        req.addHeader("traceparent", "00-" + validTraceId + "-00f067aa0ba902b7-01");
        req.addHeader("X-Trace-Id", "legacy-ignored");
        MockHttpServletResponse resp = new MockHttpServletResponse();

        AtomicReference<String> mdcTraceId = new AtomicReference<>();
        FilterChain chain = (r, s) -> mdcTraceId.set(MDC.get(TraceContext.MDC_TRACE_ID));
        filter.doFilter(req, resp, chain);

        assertEquals(validTraceId, mdcTraceId.get());
        assertNull(MDC.get(TraceContext.MDC_TRACE_ID), "MDC must be cleared after request");
        assertNull(resp.getHeader("X-Trace-Id"), "must not emit legacy X-Trace-Id header");
        String outTp = resp.getHeader("traceparent");
        assertNotNull(outTp);
        assertTrue(outTp.startsWith("00-" + validTraceId + "-"), outTp);
    }

    @Test
    void rejectsNonHexAndAllZeroTraceparentByGeneratingFreshValidContext() throws Exception {
        TraceFilter filter = new TraceFilter();
        String[] badHeaders = {
                "00-00000000000000000000000000000000-00f067aa0ba902b7-01",
                "00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",
                "00-zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz-00f067aa0ba902b7-01",
                "invalid-header"
        };
        for (String bad : badHeaders) {
            MockHttpServletRequest req = new MockHttpServletRequest();
            req.addHeader("traceparent", bad);
            MockHttpServletResponse resp = new MockHttpServletResponse();
            filter.doFilter(req, resp, (r, s) -> {});
            String outTp = resp.getHeader("traceparent");
            assertNotNull(TraceContext.parseTraceparent(outTp), "must sanitize bad header: " + bad + " -> " + outTp);
            assertNotEquals(bad, outTp);
        }
    }
}
