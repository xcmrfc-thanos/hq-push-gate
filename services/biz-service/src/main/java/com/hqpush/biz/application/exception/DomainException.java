package com.hqpush.biz.application.exception;

import org.springframework.http.HttpStatus;

/**
 * 业务域统一异常基类，携带 HTTP 状态码、业务错误码与可选 {@code Retry-After} 退避秒数。
 *
 * <p>集中定义于应用层，消除配置层或基础设施层对接口层的反向依赖。</p>
 */
public abstract class DomainException extends RuntimeException {

    private final HttpStatus httpStatus;
    private final int code;
    private final long retryAfterSeconds;

    protected DomainException(HttpStatus httpStatus, int code, String message) {
        this(httpStatus, code, message, 0L, null);
    }

    protected DomainException(HttpStatus httpStatus, int code, String message, Throwable cause) {
        this(httpStatus, code, message, 0L, cause);
    }

    protected DomainException(HttpStatus httpStatus, int code, String message,
                              long retryAfterSeconds, Throwable cause) {
        super(message, cause);
        this.httpStatus = httpStatus;
        this.code = code;
        this.retryAfterSeconds = Math.max(0L, retryAfterSeconds);
    }

    public HttpStatus httpStatus() {
        return httpStatus;
    }

    public int code() {
        return code;
    }

    public long retryAfterSeconds() {
        return retryAfterSeconds;
    }
}
