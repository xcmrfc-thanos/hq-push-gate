package com.hqpush.biz.infrastructure.client;

import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.slf4j.MDC;

import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;

/** AiScreenerClient 单测：纯 W3C traceparent 透传与响应解包。 */
class AiScreenerClientTest {

    private HttpServer server;

    @AfterEach
    void tearDown() {
        if (server != null) {
            server.stop(0);
        }
        MDC.clear();
    }

    @Test
    void screenUnwrapsSymbolsAndPropagatesPureTraceparent() throws Exception {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        final String[] traceparent = new String[1];
        final String[] xTraceId = new String[1];
        server.createContext("/api/v1/ai/screen", exchange -> {
            traceparent[0] = exchange.getRequestHeaders().getFirst("traceparent");
            xTraceId[0] = exchange.getRequestHeaders().getFirst("X-Trace-Id");
            exchange.getRequestBody().readAllBytes();
            byte[] resp = "{\"code\":0,\"data\":{\"symbols\":[{\"symbol\":\"600519\"}]}}"
                    .getBytes(StandardCharsets.UTF_8);
            exchange.getResponseHeaders().set("Content-Type", "application/json");
            exchange.sendResponseHeaders(200, resp.length);
            try (OutputStream os = exchange.getResponseBody()) {
                os.write(resp);
            }
        });
        server.start();
        String traceId = "4bf92f3577b34da6a3ce929d0e0e4736";
        MDC.put(TraceContext.MDC_TRACE_ID, traceId);

        AiScreenerClient client = new AiScreenerClient(
                OutboundHttpClients.newHttpClient(Duration.ofSeconds(2)),
                "http://127.0.0.1:" + server.getAddress().getPort());
        List<Map<String, Object>> syms = client.screen("A_SHARE", Map.of("type", "MA_BULL"),
                Map.of(), "pct_desc", 100);
        assertEquals(1, syms.size());
        assertEquals("600519", syms.get(0).get("symbol"));
        assertNull(xTraceId[0], "must not send legacy X-Trace-Id");
        assertNotNull(traceparent[0]);
        assertTrue(traceparent[0].startsWith("00-" + traceId + "-"), traceparent[0]);
    }

    @Test
    void nonZeroEnvelopeThrows() throws Exception {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/api/v1/ai/screen", exchange -> {
            exchange.getRequestBody().readAllBytes();
            byte[] resp = "{\"code\":50001,\"msg\":\"bad\"}".getBytes(StandardCharsets.UTF_8);
            exchange.getResponseHeaders().set("Content-Type", "application/json");
            exchange.sendResponseHeaders(200, resp.length);
            try (OutputStream os = exchange.getResponseBody()) {
                os.write(resp);
            }
        });
        server.start();
        AiScreenerClient client = new AiScreenerClient(
                OutboundHttpClients.newHttpClient(Duration.ofSeconds(2)),
                "http://127.0.0.1:" + server.getAddress().getPort());
        assertThrows(IllegalStateException.class, () ->
                client.screen("A_SHARE", Map.of(), Map.of(), "pct_desc", 10));
    }
}
