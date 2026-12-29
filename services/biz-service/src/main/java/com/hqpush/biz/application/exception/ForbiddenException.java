package com.hqpush.biz.application.exception;

import org.springframework.http.HttpStatus;

/**
 * 权限不足或套餐渠道受限异常（HTTP 403；默认业务码 40300，短信套餐受限为 40310）。
 */
public class ForbiddenException extends DomainException {

    public ForbiddenException(String message) {
        super(HttpStatus.FORBIDDEN, 40300, message);
    }

    public ForbiddenException(int code, String message) {
        super(HttpStatus.FORBIDDEN, code, message);
    }
}
