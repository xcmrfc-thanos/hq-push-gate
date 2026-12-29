package com.hqpush.biz.infrastructure.client;

import com.hqpush.biz.application.exception.BadRequestException;

/**
 * 登录与注册验证码校验策略接口（Strategy 模式）。
 */
public interface CaptchaVerifier {

    /**
     * 校验验证码令牌；校验失败抛出 {@link BadRequestException}。
     *
     * @param token    客户端提交的 {@code captchaToken}
     * @param clientIp 已校验的可信客户端 IP
     */
    void verify(String token, String clientIp);
}
