package com.hqpush.biz.application;

/** 开发/测试环境旁路实现；只能在 hq.profile != prod 下装配（CaptchaConfig 门禁）。 */
public class NoopCaptchaVerifier implements CaptchaVerifier {
    @Override
    public void verify(String token, String clientIp) {
        // dev bypass
    }
}
