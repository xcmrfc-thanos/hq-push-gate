package com.hqpush.biz.application;

/** 密文主密钥未配置时拒绝明文落库（prod fail-closed，docs/11 §3 50311）。 */
public class SecretStorageUnavailableException extends RuntimeException {
    public SecretStorageUnavailableException(String msg) {
        super(msg);
    }
}
