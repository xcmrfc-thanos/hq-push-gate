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

    @AfterEach
    void tearDown() {
        if (server != null) {
            server.stop(0);
        }
    }

    private AlertProxyService start(String path, int status, String json) throws Exception {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext(path, exchange -> {
            exchange.getResponseHeaders().set("Content-Type", "application/json");
            byte[] resp = json.getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(status, resp.length);
            try (OutputStream os = exchange.getResponseBody()) {
                os.write(resp);
            }
        });
        server.start();
        return new AlertProxyService("http://127.0.0.1:" + server.getAddress().getPort(), "internal-token");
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
}
