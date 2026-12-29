package com.hqpush.biz.config;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.infrastructure.client.CaptchaVerifier;
import com.hqpush.biz.infrastructure.client.NoopCaptchaVerifier;
import com.hqpush.biz.infrastructure.client.TurnstileCaptchaVerifier;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;

import java.net.http.HttpClient;
import java.util.Locale;

/**
 * 验证码策略装配配置（{@code HQ_CAPTCHA_PROVIDER=none|turnstile}）。
 *
 * <p>生产环境强制要求 {@code turnstile} 及非开发密钥；{@code none} 仅允许在非生产环境下使用。</p>
 */
@Configuration
public class CaptchaConfig {

    @Bean
    public CaptchaVerifier captchaVerifier(
            @Value("${hq.profile:dev}") String profile,
            @Value("${hq.captcha.provider:none}") String provider,
            @Value("${hq.captcha.turnstile-secret:}") String secret,
            @Value("${hq.captcha.verify-url:" + TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL + "}") String verifyUrl,
            @Value("${hq.captcha.timeout-ms:3000}") long timeoutMs,
            HttpClient sharedHttpClient,
            ObjectMapper objectMapper) {
        String p = provider == null ? "" : provider.trim().toLowerCase(Locale.ROOT);
        boolean prod = "prod".equals(profile);
        if (p.isEmpty() || "none".equals(p)) {
            if (prod) {
                throw new IllegalStateException("prod forbids disabling captcha (set HQ_CAPTCHA_PROVIDER=turnstile)");
            }
            return new NoopCaptchaVerifier();
        }
        if ("turnstile".equals(p)) {
            if (secret == null || secret.isBlank() || secret.startsWith("dev-")) {
                throw new IllegalStateException("turnstile provider requires non-dev HQ_TURNSTILE_SECRET");
            }
            return new TurnstileCaptchaVerifier(sharedHttpClient, secret, verifyUrl, timeoutMs, objectMapper);
        }
        throw new IllegalStateException("unsupported captcha provider: " + provider);
    }
}
