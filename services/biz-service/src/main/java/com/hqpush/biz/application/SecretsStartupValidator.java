package com.hqpush.biz.application;

import jakarta.annotation.PostConstruct;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Component;

/**
 * 生产启动门禁：hq.profile=prod 时必须已注入可用 HQ_MASTER_KEYS（32 字节 hex，kid 环），
 * 否则快速失败，避免运行期降级明文写入 app_secret / endpoint secret（docs/13 §四）。
 */
@Component
public class SecretsStartupValidator {

    private final boolean prod;

    public SecretsStartupValidator(@Value("${hq.profile:dev}") String profile) {
        this.prod = "prod".equals(profile);
    }

    @PostConstruct
    public void validate() {
        if (!prod) {
            return;
        }
        try {
            SecretBox.loadKeys();
        } catch (IllegalStateException e) {
            throw new IllegalStateException("hq.profile=prod 要求配置 HQ_MASTER_KEYS（AES-GCM 主密钥环）", e);
        }
    }
}
