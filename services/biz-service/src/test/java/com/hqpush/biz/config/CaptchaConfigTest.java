package com.hqpush.biz.config;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.infrastructure.client.CaptchaVerifier;
import com.hqpush.biz.infrastructure.client.NoopCaptchaVerifier;
import com.hqpush.biz.infrastructure.client.OutboundHttpClients;
import com.hqpush.biz.infrastructure.client.TurnstileCaptchaVerifier;
import org.junit.jupiter.api.Test;

import java.net.http.HttpClient;
import java.time.Duration;

import static org.junit.jupiter.api.Assertions.*;

/** 验证码策略装配与 prod 门禁单测。 */
class CaptchaConfigTest {

    private final CaptchaConfig cfg = new CaptchaConfig();
    private final HttpClient http = OutboundHttpClients.newHttpClient(Duration.ofSeconds(2));
    private final ObjectMapper om = new ObjectMapper();

    @Test
    void devDefaultsToNoopBypass() {
        CaptchaVerifier v = cfg.captchaVerifier("dev", "none", "",
                TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000, http, om);
        assertInstanceOf(NoopCaptchaVerifier.class, v);
    }

    @Test
    void prodRejectsNoneOrEmptyProvider() {
        assertThrows(IllegalStateException.class,
                () -> cfg.captchaVerifier("prod", "none", "",
                        TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000, http, om));
        assertThrows(IllegalStateException.class,
                () -> cfg.captchaVerifier("prod", "", "",
                        TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000, http, om));
    }

    @Test
    void prodTurnstileRequiresRealSecret() {
        assertThrows(IllegalStateException.class,
                () -> cfg.captchaVerifier("prod", "turnstile", "",
                        TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000, http, om));
        assertThrows(IllegalStateException.class,
                () -> cfg.captchaVerifier("prod", "turnstile", "dev-secret",
                        TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000, http, om));
        CaptchaVerifier v = cfg.captchaVerifier("prod", "turnstile", "real-secret",
                TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000, http, om);
        assertInstanceOf(TurnstileCaptchaVerifier.class, v);
    }

    @Test
    void unsupportedProviderRejected() {
        assertThrows(IllegalStateException.class,
                () -> cfg.captchaVerifier("dev", "recaptcha", "",
                        TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000, http, om));
    }
}
