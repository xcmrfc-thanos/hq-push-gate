package com.hqpush.biz.application.exception;

import org.springframework.http.HttpStatus;

/**
 * 参数校验失败或非法请求语义异常（HTTP 400，默认业务码 40010）。
 */
public class BadRequestException extends DomainException {

    public BadRequestException(String message) {
        super(HttpStatus.BAD_REQUEST, 40010, message);
    }

    public BadRequestException(int code, String message) {
        super(HttpStatus.BAD_REQUEST, code, message);
    }
}
