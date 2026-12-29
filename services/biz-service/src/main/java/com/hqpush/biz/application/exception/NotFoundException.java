package com.hqpush.biz.application.exception;

import org.springframework.http.HttpStatus;

/**
 * 资源不存在或归属校验不通过异常（HTTP 404，业务码 40401）。
 */
public class NotFoundException extends DomainException {

    public NotFoundException(String message) {
        super(HttpStatus.NOT_FOUND, 40401, message);
    }
}
