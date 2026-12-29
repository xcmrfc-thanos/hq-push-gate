package com.hqpush.biz.application.exception;

import org.springframework.http.HttpStatus;

/**
 * 主密钥未配置或密文校验失败导致的密钥存储不可用异常（HTTP 503，业务码 50311，fail-closed）。
 */
public class SecretStorageUnavailableException extends DomainException {

    public SecretStorageUnavailableException(String message) {
        super(HttpStatus.SERVICE_UNAVAILABLE, 50311, message);
    }

    public SecretStorageUnavailableException(String message, Throwable cause) {
        super(HttpStatus.SERVICE_UNAVAILABLE, 50311, message, cause);
    }
}
