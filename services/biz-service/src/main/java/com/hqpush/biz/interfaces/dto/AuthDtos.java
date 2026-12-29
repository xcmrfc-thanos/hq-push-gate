package com.hqpush.biz.interfaces.dto;

import com.fasterxml.jackson.annotation.JsonProperty;

/**
 * 鉴权、账号隐私与告警 ACK 接口请求 DTO 集合（Java 21 Record）。
 */
public final class AuthDtos {

    private AuthDtos() {
    }

    /** 注册与登录统一请求体（单一规范验证码字段 {@code captchaToken}）。 */
    public record AuthRequest(String username, String password, String captchaToken) {
    }

    /** 刷新会话请求体。 */
    public record RefreshRequest(@JsonProperty("refresh_token") String refreshToken) {
    }

    /** 自助注销请求体（单一规范口令字段 {@code password}）。 */
    public record DeleteAccountRequest(String password) {
    }

    /** 告警回执请求体。 */
    public record AlertAckRequest(@JsonProperty("delivery_id") String deliveryId) {
    }
}
