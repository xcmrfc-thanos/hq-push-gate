package com.hqpush.biz.application;

import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;

/** notify 用户数据内部端点代理：信封解包与错误处理。 */
class AlertProxyServiceTest {

    private HttpServer server;
    private volatile String lastRequestPath;
    private volatile String lastRequestBody;
    private volatile String lastInternalToken;

    @AfterEach
    void tearDown() {
        if (server != null) {
            server.stop(0);
        }
    }

    private String startServer(String path, int status, String json) throws Exception {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext(path, exchange -> {
            lastRequestPath = exchange.getRequestURI().toString();
            lastInternalToken = exchange.getRequestHeaders().getFirst("X-Internal-Token");
            lastRequestBody = new String(exchange.getRequestBody().readAllBytes(), StandardCharsets.UTF_8);
            exchange.getResponseHeaders().set("Content-Type", "application/json");
            byte[] resp = json.getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(status, resp.length);
            try (OutputStream os = exchange.getResponseBody()) {
                os.write(resp);
            }
        });
        server.start();
        return "http://127.0.0.1:" + server.getAddress().getPort();
    }

    private AlertProxyService start(String path, int status, String json) throws Exception {
        return new AlertProxyService(startServer(path, status, json), "internal-token");
    }

    @Test
    void exportUnwrapsNotifyEnvelope() throws Exception {
        AlertProxyService svc = start("/internal/v1/users/uid-1/export", 200,
                "{\"code\":0,\"msg\":\"ok\",\"data\":{\"user_id\":\"uid-1\",\"notify_send_logs\":[],\"alert_records\":[]}}");
        Map<String, Object> data = svc.exportUserData("uid-1");
        assertEquals("uid-1", data.get("user_id"));
        assertTrue(data.containsKey("notify_send_logs"));
    }

    @Test
    void deleteUnwrapsNotifyEnvelope() throws Exception {
        AlertProxyService svc = start("/internal/v1/users/uid-1/data", 200,
                "{\"code\":0,\"msg\":\"ok\",\"data\":{\"deleted\":{\"notify_send_log\":2,\"alert_record\":3}}}");
        Map<String, Object> data = svc.deleteUserData("uid-1");
        assertTrue(data.containsKey("deleted"));
    }

    @Test
    void nonZeroEnvelopeRejected() throws Exception {
        AlertProxyService svc = start("/internal/v1/users/uid-1/export", 200,
                "{\"code\":50313,\"msg\":\"export user data failed\"}");
        assertThrows(IllegalStateException.class, () -> svc.exportUserData("uid-1"));
    }

    @Test
    void pullDownstream503MapsToDependencyUnavailable() throws Exception {
        AlertProxyService svc = start("/internal/alerts", 503,
                "{\"code\":50300,\"msg\":\"notify overloaded\"}");
        PrivacyDependencyException ex = assertThrows(PrivacyDependencyException.class,
                () -> svc.pull("uid-1", 0, 50));
        assertTrue(ex.getMessage().contains("notify overloaded"));
    }

    @Test
    void pullDownstream4xxMapsToSemanticBadRequest() throws Exception {
        AlertProxyService svc = start("/internal/alerts", 400,
                "{\"code\":40005,\"msg\":\"invalid cursor\"}");
        IllegalArgumentException ex = assertThrows(IllegalArgumentException.class,
                () -> svc.pull("uid-1", -1, 50));
        assertTrue(ex.getMessage().contains("invalid cursor"));
    }

    @Test
    void ackSendsUserIdAndHandlesOk() throws Exception {
        AlertProxyService svc = start("/internal/alerts/ack", 200,
                "{\"code\":0,\"msg\":\"ok\",\"data\":{\"updated\":true}}");
        assertTrue(svc.ack("uid-9", "delivery-1"));
        assertTrue(lastRequestBody.contains("\"user_id\":\"uid-9\""));
        assertTrue(lastRequestBody.contains("\"delivery_id\":\"delivery-1\""));
    }

    @Test
    void ackNonZeroCodeReturnsFalse() throws Exception {
        AlertProxyService svc = start("/internal/alerts/ack", 200,
                "{\"code\":40401,\"msg\":\"not found\"}");
        assertFalse(svc.ack("uid-9", "delivery-1"));
    }

    @Test
    void ackDownstream503MapsToDependencyUnavailable() throws Exception {
        AlertProxyService svc = start("/internal/alerts/ack", 503,
                "{\"code\":50300,\"msg\":\"notify down\"}");
        PrivacyDependencyException ex = assertThrows(PrivacyDependencyException.class,
                () -> svc.ack("uid-9", "delivery-1"));
        assertTrue(ex.getMessage().contains("notify down"));
    }

    @Test
    void ackDownstream4xxMapsToSemanticBadRequest() throws Exception {
        AlertProxyService svc = start("/internal/alerts/ack", 400,
                "{\"code\":40005,\"msg\":\"user_id required\"}");
        IllegalArgumentException ex = assertThrows(IllegalArgumentException.class,
                () -> svc.ack("uid-9", "delivery-1"));
        assertTrue(ex.getMessage().contains("user_id required"));
    }

    @Test
    void outboundRequestsUseCurrentTokenFromInternalTokenService() throws Exception {
        String url = startServer("/internal/v1/hooks/test", 200, "{\"code\":0,\"msg\":\"ok\"}");
        AlertProxyService svc = new AlertProxyService(url,
                new InternalTokenService("new-token", "old-token", "dev"));
        Map<String, Object> resp = svc.testWebhook("uid-1");
        assertEquals(0, resp.get("code"));
        assertEquals("new-token", lastInternalToken);
    }

    @Test
    void testWebhookDownstream4xxMapsToBadRequest() throws Exception {
        AlertProxyService svc = start("/internal/v1/hooks/test", 400,
                "{\"code\":40010,\"msg\":\"user_id required\"}");
        IllegalArgumentException ex = assertThrows(IllegalArgumentException.class,
                () -> svc.testWebhook("uid-1"));
        assertTrue(ex.getMessage().contains("user_id required"));
    }

    @Test
    void testWebhookDownstream502MapsToDependencyUnavailableInsteadOfHttp200() throws Exception {
        AlertProxyService svc = start("/internal/v1/hooks/test", 502,
                "{\"code\":50312,\"msg\":\"webhook unreachable\"}");
        PrivacyDependencyException ex = assertThrows(PrivacyDependencyException.class,
                () -> svc.testWebhook("uid-1"));
        assertTrue(ex.getMessage().contains("webhook unreachable"));
    }

    @Test
    void testEndpointEmptyResponseMapsToDependencyUnavailable() throws Exception {
        AlertProxyService svc = start("/internal/v1/hooks/endpoint-test", 200, "null");
        assertThrows(PrivacyDependencyException.class,
                () -> svc.testEndpoint(Map.of("user_id", "uid-1")));
    }

    @Test
    void pushRadarHookDownstream5xxMapsToDependencyUnavailable() throws Exception {
        AlertProxyService svc = start("/internal/v1/hooks/radar", 503,
                "{\"code\":50313,\"msg\":\"radar store unavailable\"}");
        PrivacyDependencyException ex = assertThrows(PrivacyDependencyException.class,
                () -> svc.pushRadarHook(Map.of("user_id", "uid-1")));
        assertTrue(ex.getMessage().contains("radar store unavailable"));
    }

    @Test
    void exportDownstream503MapsToDependencyUnavailable() throws Exception {
        AlertProxyService svc = start("/internal/v1/users/uid-1/export", 503,
                "{\"code\":50313,\"msg\":\"notify store down\"}");
        PrivacyDependencyException ex = assertThrows(PrivacyDependencyException.class,
                () -> svc.exportUserData("uid-1"));
        assertTrue(ex.getMessage().contains("notify store down"));
    }

    @Test
    void deleteDownstream4xxMapsToSemanticBadRequest() throws Exception {
        AlertProxyService svc = start("/internal/v1/users/uid-1/data", 400,
                "{\"code\":40010,\"msg\":\"invalid uid\"}");
        IllegalArgumentException ex = assertThrows(IllegalArgumentException.class,
                () -> svc.deleteUserData("uid-1"));
        assertTrue(ex.getMessage().contains("invalid uid"));
    }
}
