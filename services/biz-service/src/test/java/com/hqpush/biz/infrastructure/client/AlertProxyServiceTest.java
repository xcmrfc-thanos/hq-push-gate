package com.hqpush.biz.infrastructure.client;

import com.hqpush.biz.application.exception.DependencyUnavailableException;
import com.hqpush.biz.infrastructure.security.InternalTokenService;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.slf4j.MDC;

import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;

/** AlertProxyService 单测：纯 W3C traceparent 透传、内部令牌出站与错误映射。 */
class AlertProxyServiceTest {

    private HttpServer server;
    private volatile String lastTraceparent;
    private volatile String lastXTraceId;
    private volatile String lastInternalToken;
    private volatile String lastBody;

    @AfterEach
    void tearDown() {
        if (server != null) {
            server.stop(0);
        }
        MDC.clear();
    }

    private AlertProxyService start(String path, int status, String json) throws Exception {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext(path, exchange -> {
            lastTraceparent = exchange.getRequestHeaders().getFirst("traceparent");
            lastXTraceId = exchange.getRequestHeaders().getFirst("X-Trace-Id");
            lastInternalToken = exchange.getRequestHeaders().getFirst("X-Internal-Token");
            lastBody = new String(exchange.getRequestBody().readAllBytes(), StandardCharsets.UTF_8);
            exchange.getResponseHeaders().set("Content-Type", "application/json");
            byte[] resp = json.getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(status, resp.length);
            try (OutputStream os = exchange.getResponseBody()) {
                os.write(resp);
            }
        });
        server.start();
        String url = "http://127.0.0.1:" + server.getAddress().getPort();
        return new AlertProxyService(
                OutboundHttpClients.newHttpClient(Duration.ofSeconds(2)),
                url, new InternalTokenService("cur-tok", "old-tok", "dev"));
    }

    @Test
    void propagatesPureW3cTraceparentWithoutXTraceId() throws Exception {
        AlertProxyService svc = start("/internal/alerts/ack", 200, "{\"code\":0,\"msg\":\"ok\"}");
        String traceId = "4bf92f3577b34da6a3ce929d0e0e4736";
        MDC.put(TraceContext.MDC_TRACE_ID, traceId);

        assertTrue(svc.ack("uid-9", "del-1"));
        assertEquals("cur-tok", lastInternalToken);
        assertNull(lastXTraceId, "must not send legacy X-Trace-Id");
        assertNotNull(lastTraceparent);
        assertTrue(lastTraceparent.startsWith("00-" + traceId + "-"), lastTraceparent);
        assertTrue(lastBody.contains("\"delivery_id\":\"del-1\""));
    }

    @Test
    void mapsDownstream4xxAnd5xxProperly() throws Exception {
        AlertProxyService svc503 = start("/internal/alerts", 503, "{\"code\":50300,\"msg\":\"overloaded\"}");
        DependencyUnavailableException ex503 = assertThrows(DependencyUnavailableException.class,
                () -> svc503.pull("uid-1", 0, 50));
        assertTrue(ex503.getMessage().contains("overloaded"));
        server.stop(0);

        AlertProxyService svc400 = start("/internal/v1/users/uid-1/data", 400, "{\"code\":40010,\"msg\":\"bad uid\"}");
        IllegalArgumentException ex400 = assertThrows(IllegalArgumentException.class,
                () -> svc400.deleteUserData("uid-1"));
        assertTrue(ex400.getMessage().contains("bad uid"));
    }

    @Test
    void unwrapsExportAndPushRadarHookResponses() throws Exception {
        AlertProxyService svc = start("/internal/v1/users/uid-1/export", 200,
                "{\"code\":0,\"msg\":\"ok\",\"data\":{\"user_id\":\"uid-1\"}}");
        Map<String, Object> exported = svc.exportUserData("uid-1");
        assertEquals("uid-1", exported.get("user_id"));
        server.stop(0);

        AlertProxyService radarSvc = start("/internal/v1/hooks/radar", 503,
                "{\"code\":50313,\"msg\":\"store down\"}");
        assertThrows(DependencyUnavailableException.class,
                () -> radarSvc.pushRadarHook(Map.of("user_id", "uid-1")));
    }
}
