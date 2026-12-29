package com.hqpush.biz.infrastructure.client;

/**
 * 开发与测试环境验证码旁路策略（仅允许在非 {@code prod} 环境下由 {@code CaptchaConfig} 装配）。
 */
public class NoopCaptchaVerifier implements CaptchaVerifier {

    @Override
    public void verify(String token, String clientIp) {
        // 开发环境显式旁路
    }
}
