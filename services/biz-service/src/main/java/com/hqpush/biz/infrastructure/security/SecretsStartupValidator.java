package com.hqpush.biz.infrastructure.security;

import jakarta.annotation.PostConstruct;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Component;

/**
 * 生产主密钥启动门禁：{@code hq.profile=prod} 时强制校验 {@link SecretBox} 密钥环已配置。
 */
@Component
public class SecretsStartupValidator {

    private final SecretBox secretBox;
    private final boolean prod;

    public SecretsStartupValidator(SecretBox secretBox, @Value("${hq.profile:dev}") String profile) {
        this.secretBox = secretBox;
        this.prod = "prod".equals(profile);
    }

    @PostConstruct
    public void validate() {
        if (prod) {
            secretBox.requireConfigured();
        }
    }
}
