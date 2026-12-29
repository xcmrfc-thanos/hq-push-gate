package com.hqpush.biz.infrastructure.client;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.exception.BadRequestException;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.atomic.AtomicReference;

import static org.junit.jupiter.api.Assertions.*;

/** Turnstile 验证码校验策略单测（注入 ObjectMapper + fail-closed）。 */
class TurnstileCaptchaVerifierTest {

    private final ObjectMapper om = new ObjectMapper();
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
    void successPassesAndSubmitsSecretTokenRemoteIp() throws Exception {
        AtomicReference<String> received = new AtomicReference<>();
        String url = startServer(200, "{\"success\":true}", received);
        TurnstileCaptchaVerifier v = new TurnstileCaptchaVerifier("turnstile-secret", url, 2000, om);
        assertDoesNotThrow(() -> v.verify("token-abc", "203.0.113.5"));
        assertTrue(received.get().contains("secret=turnstile-secret"));
        assertTrue(received.get().contains("response=token-abc"));
        assertTrue(received.get().contains("remoteip=203.0.113.5"));
    }

    @Test
    void rejectsBlankTokenFalseSuccessAndHttpError() throws Exception {
        TurnstileCaptchaVerifier offline = new TurnstileCaptchaVerifier("s", "http://127.0.0.1:1/siteverify", 500, om);
        assertThrows(BadRequestException.class, () -> offline.verify(" ", "1.1.1.1"));

        String failUrl = startServer(200, "{\"success\":false}", null);
        assertThrows(BadRequestException.class,
                () -> new TurnstileCaptchaVerifier("s", failUrl, 2000, om).verify("bad", "1.1.1.1"));
        server.stop(0);

        String errUrl = startServer(500, "{}", null);
        assertThrows(BadRequestException.class,
                () -> new TurnstileCaptchaVerifier("s", errUrl, 2000, om).verify("tok", null));
    }
}
