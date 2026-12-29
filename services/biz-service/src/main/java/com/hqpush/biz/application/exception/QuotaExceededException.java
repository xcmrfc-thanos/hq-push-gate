package com.hqpush.biz.application.exception;

import org.springframework.http.HttpStatus;

/**
 * 超出套餐配额上限异常（HTTP 429，业务码 42910，附带保守退避 {@code Retry-After: 3600}）。
 */
public class QuotaExceededException extends DomainException {

    public QuotaExceededException(String message) {
        super(HttpStatus.TOO_MANY_REQUESTS, 42910, message, 3600L, null);
    }
}
