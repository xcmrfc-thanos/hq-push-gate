package com.hqpush.biz.config;

import com.hqpush.biz.application.CaptchaVerifier;
import com.hqpush.biz.application.NoopCaptchaVerifier;
import com.hqpush.biz.application.TurnstileCaptchaVerifier;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;

import java.util.Locale;

/**
 * 验证码 provider 装配：HQ_CAPTCHA_PROVIDER=none|turnstile。
 * 安全约束：hq.profile=prod 禁止 none/空（必须 turnstile 且配置非 dev secret）；
 * dev 默认 none 旁路（仅本机联调，prod 启动失败）。
 */
@Configuration
public class CaptchaConfig {

    @Bean
    public CaptchaVerifier captchaVerifier(
            @Value("${hq.profile:dev}") String profile,
            @Value("${hq.captcha.provider:none}") String provider,
            @Value("${hq.captcha.turnstile-secret:}") String secret,
            @Value("${hq.captcha.verify-url:" + TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL + "}") String verifyUrl,
            @Value("${hq.captcha.timeout-ms:3000}") long timeoutMs) {
        String p = provider == null ? "" : provider.trim().toLowerCase(Locale.ROOT);
        boolean prod = "prod".equals(profile);
        if (p.isEmpty() || "none".equals(p)) {
            if (prod) {
                throw new IllegalStateException("hq.profile=prod 禁止关闭验证码（HQ_CAPTCHA_PROVIDER=turnstile）");
            }
            return new NoopCaptchaVerifier();
        }
        if ("turnstile".equals(p)) {
            if (secret == null || secret.isBlank() || secret.startsWith("dev-")) {
                throw new IllegalStateException("turnstile provider requires HQ_TURNSTILE_SECRET (non-dev)");
            }
            return new TurnstileCaptchaVerifier(secret, verifyUrl, timeoutMs);
        }
        throw new IllegalStateException("unsupported captcha provider: " + provider);
    }
}
