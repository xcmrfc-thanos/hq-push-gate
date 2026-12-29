package com.hqpush.biz.infrastructure.client;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.exception.BadRequestException;

import java.net.URI;
import java.net.URLEncoder;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.Objects;

/**
 * Cloudflare Turnstile 验证码策略实现（fail-closed：网络或解析失败一律视为验证不通过）。
 */
public class TurnstileCaptchaVerifier implements CaptchaVerifier {

    public static final String DEFAULT_VERIFY_URL =
            "https://challenges.cloudflare.com/turnstile/v0/siteverify";

    private final String secret;
    private final URI verifyUri;
    private final HttpClient http;
    private final Duration timeout;
    private final ObjectMapper mapper;

    public TurnstileCaptchaVerifier(String secret, String verifyUrl, long timeoutMs, ObjectMapper mapper) {
        this(OutboundHttpClients.newHttpClient(Duration.ofMillis(Math.max(500L, timeoutMs))),
                secret, verifyUrl, timeoutMs, mapper);
    }

    public TurnstileCaptchaVerifier(HttpClient httpClient, String secret, String verifyUrl,
                                    long timeoutMs, ObjectMapper mapper) {
        if (secret == null || secret.isBlank()) {
            throw new IllegalArgumentException("turnstile secret required");
        }
        this.secret = secret.trim();
        this.verifyUri = URI.create(
                verifyUrl == null || verifyUrl.isBlank() ? DEFAULT_VERIFY_URL : verifyUrl.trim());
        this.timeout = Duration.ofMillis(Math.max(500L, timeoutMs));
        this.http = Objects.requireNonNull(httpClient, "httpClient");
        this.mapper = Objects.requireNonNull(mapper, "objectMapper");
    }

    @Override
    public void verify(String token, String clientIp) {
        if (token == null || token.isBlank()) {
            throw new BadRequestException("captcha token required");
        }
        StringBuilder form = new StringBuilder()
                .append("secret=").append(enc(secret))
                .append("&response=").append(enc(token.trim()));
        if (clientIp != null && !clientIp.isBlank()) {
            form.append("&remoteip=").append(enc(clientIp.trim()));
        }
        HttpRequest req = HttpRequest.newBuilder(verifyUri)
                .timeout(timeout)
                .header("Content-Type", "application/x-www-form-urlencoded")
                .POST(HttpRequest.BodyPublishers.ofString(form.toString(), StandardCharsets.UTF_8))
                .build();
        try {
            HttpResponse<String> resp = http.send(req, HttpResponse.BodyHandlers.ofString(StandardCharsets.UTF_8));
            if (resp.statusCode() != 200) {
                throw new BadRequestException("captcha verification failed");
            }
            JsonNode root = mapper.readTree(resp.body() == null ? "{}" : resp.body());
            if (!root.path("success").asBoolean(false)) {
                throw new BadRequestException("captcha verification failed");
            }
        } catch (BadRequestException e) {
            throw e;
        } catch (Exception e) {
            throw new BadRequestException("captcha verification unavailable");
        }
    }

    private static String enc(String s) {
        return URLEncoder.encode(s, StandardCharsets.UTF_8);
    }
}
