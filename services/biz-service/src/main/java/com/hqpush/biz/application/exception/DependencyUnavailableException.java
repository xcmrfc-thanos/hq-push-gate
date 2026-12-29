package com.hqpush.biz.application.exception;

import org.springframework.http.HttpStatus;

/**
 * 下游核心依赖（Redis、notify 等）暂不可用异常（HTTP 503，业务码 50300）。
 */
public class DependencyUnavailableException extends DomainException {

    public DependencyUnavailableException(String message) {
        super(HttpStatus.SERVICE_UNAVAILABLE, 50300, message);
    }

    public DependencyUnavailableException(String message, Throwable cause) {
        super(HttpStatus.SERVICE_UNAVAILABLE, 50300, message, cause);
    }
}
