package com.hqpush.biz.application.radar;

import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.slf4j.MDC;

import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;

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
    void screenUnwrapsSymbolsAndPropagatesTraceIdHeader() throws Exception {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        final String[] traceHeader = new String[1];
        final String[] path = new String[1];
        server.createContext("/api/v1/ai/screen", exchange -> {
            traceHeader[0] = exchange.getRequestHeaders().getFirst("X-Trace-Id");
            path[0] = exchange.getRequestURI().getPath();
            exchange.getRequestBody().readAllBytes();
            byte[] resp = ("{\"code\":0,\"data\":{\"symbols\":[{\"symbol\":\"600519\"}]}}")
                    .getBytes(StandardCharsets.UTF_8);
            exchange.getResponseHeaders().set("Content-Type", "application/json");
            exchange.sendResponseHeaders(200, resp.length);
            try (OutputStream os = exchange.getResponseBody()) {
                os.write(resp);
            }
        });
        server.start();
        MDC.put("trace_id", "trace-abc-123");
        AiScreenerClient client = new AiScreenerClient("http://127.0.0.1:" + server.getAddress().getPort());
        List<Map<String, Object>> syms = client.screen("A_SHARE", Map.of("type", "MA_BULL"),
                Map.of(), "pct_desc", 100);
        assertEquals(1, syms.size());
        assertEquals("600519", syms.get(0).get("symbol"));
        assertEquals("/api/v1/ai/screen", path[0]);
        assertEquals("trace-abc-123", traceHeader[0]);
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
        AiScreenerClient client = new AiScreenerClient("http://127.0.0.1:" + server.getAddress().getPort());
        assertThrows(IllegalStateException.class, () ->
                client.screen("A_SHARE", Map.of(), Map.of(), "pct_desc", 10));
    }
}
