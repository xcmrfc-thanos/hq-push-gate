package com.hqpush.biz.config;

import com.hqpush.biz.application.CaptchaVerifier;
import com.hqpush.biz.application.NoopCaptchaVerifier;
import com.hqpush.biz.application.TurnstileCaptchaVerifier;
import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.*;

/** provider 选择与 prod 门禁（dev bypass 仅限非 prod）。 */
class CaptchaConfigTest {

    private final CaptchaConfig cfg = new CaptchaConfig();

    @Test
    void devDefaultsToNoopBypass() {
        CaptchaVerifier v = cfg.captchaVerifier("dev", "none", "", TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000);
        assertInstanceOf(NoopCaptchaVerifier.class, v);
    }

    @Test
    void prodRejectsNoneOrEmptyProvider() {
        assertThrows(IllegalStateException.class,
                () -> cfg.captchaVerifier("prod", "none", "", TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000));
        assertThrows(IllegalStateException.class,
                () -> cfg.captchaVerifier("prod", "", "", TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000));
    }

    @Test
    void prodTurnstileRequiresRealSecret() {
        assertThrows(IllegalStateException.class,
                () -> cfg.captchaVerifier("prod", "turnstile", "", TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000));
        assertThrows(IllegalStateException.class,
                () -> cfg.captchaVerifier("prod", "turnstile", "dev-secret", TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000));
        CaptchaVerifier v = cfg.captchaVerifier("prod", "turnstile", "real-secret",
                TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000);
        assertInstanceOf(TurnstileCaptchaVerifier.class, v);
    }

    @Test
    void unsupportedProviderRejected() {
        assertThrows(IllegalStateException.class,
                () -> cfg.captchaVerifier("dev", "recaptcha", "", TurnstileCaptchaVerifier.DEFAULT_VERIFY_URL, 1000));
    }
}
