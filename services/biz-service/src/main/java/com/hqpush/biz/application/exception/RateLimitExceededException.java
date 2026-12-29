package com.hqpush.biz.application.exception;

import org.springframework.http.HttpStatus;

/**
 * 频率限制或账号连续失败锁定异常（HTTP 429，业务码 42901，附带 {@code Retry-After} 秒数）。
 */
public class RateLimitExceededException extends DomainException {

    public RateLimitExceededException(String message, long retryAfterSeconds) {
        super(HttpStatus.TOO_MANY_REQUESTS, 42901, message, Math.max(1L, retryAfterSeconds), null);
    }

    public RateLimitExceededException(long retryAfterSeconds) {
        this("rate limit exceeded", retryAfterSeconds);
    }
}
