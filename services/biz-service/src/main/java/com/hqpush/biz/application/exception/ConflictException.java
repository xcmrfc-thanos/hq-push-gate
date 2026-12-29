package com.hqpush.biz.application.exception;

import org.springframework.http.HttpStatus;

/**
 * 唯一约束或资源状态冲突异常（HTTP 409，业务码 40902）。
 */
public class ConflictException extends DomainException {

    public ConflictException(String message) {
        super(HttpStatus.CONFLICT, 40902, message);
    }
}
