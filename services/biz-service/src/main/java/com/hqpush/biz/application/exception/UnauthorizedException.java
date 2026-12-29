package com.hqpush.biz.application.exception;

import org.springframework.http.HttpStatus;

/**
 * 身份认证失败异常（HTTP 401；默认业务码 40101，内部令牌校验失败为 40103）。
 */
public class UnauthorizedException extends DomainException {

    public UnauthorizedException(String message) {
        super(HttpStatus.UNAUTHORIZED, 40101, message);
    }

    public UnauthorizedException(int code, String message) {
        super(HttpStatus.UNAUTHORIZED, code, message);
    }
}
