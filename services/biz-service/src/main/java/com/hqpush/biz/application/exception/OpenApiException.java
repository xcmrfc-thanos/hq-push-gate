package com.hqpush.biz.application.exception;

import org.springframework.http.HttpStatus;

/**
 * 开放平台 AK/SK 验签、防重放或限流异常（40104/40105/40106/42901/50311）。
 */
public class OpenApiException extends DomainException {

    public OpenApiException(int code, int httpStatus, String message) {
        this(code, httpStatus, message, 0);
    }

    public OpenApiException(int code, int httpStatus, String message, int retryAfterSeconds) {
        super(HttpStatus.valueOf(httpStatus), code, message, retryAfterSeconds, null);
    }

    public int getCode() {
        return code();
    }

    public int getHttpStatus() {
        return httpStatus().value();
    }

    public int getRetryAfter() {
        return (int) retryAfterSeconds();
    }
}
