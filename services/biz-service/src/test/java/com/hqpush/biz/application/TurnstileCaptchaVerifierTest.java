package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.atomic.AtomicReference;

import static org.junit.jupiter.api.Assertions.*;

/** Turnstile 兼容验证：form 提交 secret/response/remoteip，解析 success，失败/异常一律拒绝。 */
class TurnstileCaptchaVerifierTest {

    private HttpServer server;

    @AfterEach
    void tearDown() {
        if (server != null) {
            server.stop(0);
        }
    }

    private String startServer(int status, String json, AtomicReference<String> bodyOut) throws Exception {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/siteverify", exchange -> {
            String body = new String(exchange.getRequestBody().readAllBytes(), StandardCharsets.UTF_8);
            if (bodyOut != null) {
                bodyOut.set(body);
            }
            byte[] resp = json.getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(status, resp.length);
            try (OutputStream os = exchange.getResponseBody()) {
                os.write(resp);
            }
        });
        server.start();
        return "http://127.0.0.1:" + server.getAddress().getPort() + "/siteverify";
    }

    @Test
    void successResponsePassesAndSendsSecretTokenRemoteIp() throws Exception {
        AtomicReference<String> received = new AtomicReference<>();
        String url = startServer(200, "{\"success\":true}", received);
        TurnstileCaptchaVerifier v = new TurnstileCaptchaVerifier("turnstile-secret", url, 2000);
        assertDoesNotThrow(() -> v.verify("token-abc", "203.0.113.5"));
        String body = received.get();
        assertTrue(body.contains("secret=turnstile-secret"), body);
        assertTrue(body.contains("response=token-abc"), body);
        assertTrue(body.contains("remoteip=203.0.113.5"), body);
    }

    @Test
    void missingTokenRejectedWithoutHttpCall() {
        TurnstileCaptchaVerifier v = new TurnstileCaptchaVerifier("s", "http://127.0.0.1:1/siteverify", 500);
        var ex = assertThrows(RuleService.BadRequestException.class, () -> v.verify(" ", "1.1.1.1"));
        assertTrue(ex.getMessage().contains("required"));
    }

    @Test
    void unsuccessfulResponseRejected() throws Exception {
        String url = startServer(200, "{\"success\":false,\"error-codes\":[\"invalid-input-response\"]}", null);
        TurnstileCaptchaVerifier v = new TurnstileCaptchaVerifier("s", url, 2000);
        var ex = assertThrows(RuleService.BadRequestException.class, () -> v.verify("bad", "1.1.1.1"));
        assertTrue(ex.getMessage().contains("failed"));
    }

    @Test
    void non200Rejected() throws Exception {
        String url = startServer(500, "{}", null);
        TurnstileCaptchaVerifier v = new TurnstileCaptchaVerifier("s", url, 2000);
        assertThrows(RuleService.BadRequestException.class, () -> v.verify("tok", null));
    }

    @Test
    void injectedObjectMapperParsesVerificationResponse() throws Exception {
        AtomicReference<String> received = new AtomicReference<>();
        String url = startServer(200, "{\"success\":true}", received);
        TurnstileCaptchaVerifier v = new TurnstileCaptchaVerifier(
                "turnstile-secret", url, 2000, new ObjectMapper());
        assertDoesNotThrow(() -> v.verify("token-xyz", "203.0.113.7"));
        assertTrue(received.get().contains("remoteip=203.0.113.7"));
    }
}
