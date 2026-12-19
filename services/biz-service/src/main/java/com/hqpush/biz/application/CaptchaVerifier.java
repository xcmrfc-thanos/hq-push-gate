package com.hqpush.biz.application;

/**
 * 登录/注册验证码校验抽象（docs/13 §四 防滥用与风控）。
 * 生产可插拔 Turnstile 兼容服务；dev 可显式配置 noop 旁路（prod 启动门禁拒绝）。
 */
public interface CaptchaVerifier {

    /**
     * 校验验证码；通过返回，不通过抛 {@link RuleService.BadRequestException}（HTTP 400 / code 40010）。
     * @param token 客户端提交的 captcha token（字段 captcha_token / captchaToken / cf-turnstile-response）
     * @param clientIp 连接来源地址（仅取直连 remoteAddr，不信任客户端 XFF）
     */
    void verify(String token, String clientIp);
}
