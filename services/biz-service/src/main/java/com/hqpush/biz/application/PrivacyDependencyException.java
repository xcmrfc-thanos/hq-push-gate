package com.hqpush.biz.application;

/** 账号导出/注销依赖的外部用户数据服务（notify /internal/v1/users/*）不可用。 */
public class PrivacyDependencyException extends RuntimeException {
    public PrivacyDependencyException(String msg, Throwable cause) {
        super(msg, cause);
    }
}
