package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.springframework.beans.factory.annotation.Autowired;

import java.net.URI;
import java.net.URLEncoder;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.time.Duration;

/**
 * Cloudflare Turnstile 兼容校验器（POST {verify-url} form: secret, response, remoteip）。
 * 响应 JSON {"success": true|false, ...}；网络/解析异常按失败处理（fail-closed，防绕过）。
 */
public class TurnstileCaptchaVerifier implements CaptchaVerifier {

    public static final String DEFAULT_VERIFY_URL = "https://challenges.cloudflare.com/turnstile/v0/siteverify";

    private final String secret;
    private final URI verifyUri;
    private final HttpClient http;
    private final Duration timeout;
    private ObjectMapper mapper;

    /** 兼容旧 3 参构造（非容器场景使用默认 ObjectMapper）。 */
    public TurnstileCaptchaVerifier(String secret, String verifyUrl, long timeoutMs) {
        this(secret, verifyUrl, timeoutMs, new ObjectMapper());
    }

    /** 支持注入 Spring 容器统一配置的 ObjectMapper；null 时回退默认实例。 */
    public TurnstileCaptchaVerifier(String secret, String verifyUrl, long timeoutMs, ObjectMapper objectMapper) {
        if (secret == null || secret.isBlank()) {
            throw new IllegalArgumentException("turnstile secret required");
        }
        this.secret = secret.trim();
        this.verifyUri = URI.create(verifyUrl == null || verifyUrl.isBlank() ? DEFAULT_VERIFY_URL : verifyUrl.trim());
        this.timeout = Duration.ofMillis(Math.max(500, timeoutMs));
        this.http = HttpClient.newBuilder().connectTimeout(this.timeout).build();
        this.mapper = objectMapper == null ? new ObjectMapper() : objectMapper;
    }

    /** 由 Spring 容器装配（CaptchaConfig @Bean 返回实例同样会走 BeanPostProcessor 注入）。 */
    @Autowired(required = false)
    public void setObjectMapper(ObjectMapper objectMapper) {
        if (objectMapper != null) {
            this.mapper = objectMapper;
        }
    }

    @Override
    public void verify(String token, String clientIp) {
        if (token == null || token.isBlank()) {
            throw new RuleService.BadRequestException("captcha token required");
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
                throw new RuleService.BadRequestException("captcha verification failed");
            }
            JsonNode root = mapper.readTree(resp.body() == null ? "{}" : resp.body());
            if (!root.path("success").asBoolean(false)) {
                throw new RuleService.BadRequestException("captcha verification failed");
            }
        } catch (RuleService.BadRequestException e) {
            throw e;
        } catch (Exception e) {
            throw new RuleService.BadRequestException("captcha verification unavailable");
        }
    }

    private static String enc(String s) {
        return URLEncoder.encode(s, StandardCharsets.UTF_8);
    }
}
