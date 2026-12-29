package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.ConflictException;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.domain.DeveloperConfig;
import com.hqpush.biz.infrastructure.persistence.DeveloperMapper;
import com.hqpush.biz.infrastructure.security.OpenApiVerifier;
import com.hqpush.biz.infrastructure.security.SecretBox;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.security.SecureRandom;
import java.util.HexFormat;

/**
 * 开放平台开发者接入配置服务（AK/SK 签发、密钥轮换与推送模式切换）。
 *
 * <p>{@code app_secret} 强制经 {@link SecretBox} 加密为 {@code v1:} 密文落库（fail-closed），
 * 明文仅在创建或轮换响应中返回一次；轮换与推送模式变更提交后主动失效 {@link OpenApiVerifier} 缓存。</p>
 */
@Service
public class DeveloperService {

    private static final SecureRandom RNG = new SecureRandom();

    private final DeveloperMapper devs;
    private final SecretBox secretBox;
    private final OpenApiVerifier openApiVerifier;

    @Autowired
    public DeveloperService(DeveloperMapper devs, SecretBox secretBox, OpenApiVerifier openApiVerifier) {
        this.devs = devs;
        this.secretBox = secretBox;
        this.openApiVerifier = openApiVerifier;
    }

    public DeveloperService(DeveloperMapper devs, SecretBox secretBox) {
        this(devs, secretBox, null);
    }

    public record Issued(DeveloperConfig cfg, String plainSecret) {
    }

    public DeveloperConfig getByUser(String userId) {
        return devs.findByUser(userId);
    }

    @Transactional
    public Issued create(String userId, String pushMode) {
        String mode = normalizePushMode(pushMode, true);
        if (devs.findByUser(userId) != null) {
            throw new ConflictException("developer config exists (use rotate)");
        }
        String plain = newAppSecret();
        DeveloperConfig cfg = new DeveloperConfig();
        cfg.setUserId(userId);
        cfg.setAccessKey("ak_" + randomHex(12));
        cfg.setAppSecret(secretBox.encrypt(plain));
        cfg.setPushMode(mode);
        cfg.setPushSubscribeChanged(false);
        try {
            devs.insert(cfg);
        } catch (DuplicateKeyException e) {
            throw new ConflictException("developer config exists (use rotate)");
        }
        return new Issued(cfg, plain);
    }

    @Transactional
    public Issued rotate(String userId) {
        DeveloperConfig cur = devs.findByUser(userId);
        if (cur == null) {
            throw new NotFoundException("developer config not found");
        }
        String plain = newAppSecret();
        cur.setAppSecret(secretBox.encrypt(plain));
        devs.updateSecret(userId, cur.getAppSecret());
        invalidateCacheAfterCommit(cur.getAccessKey());
        return new Issued(cur, plain);
    }

    @Transactional
    public void updatePush(String userId, String pushMode) {
        DeveloperConfig cur = devs.findByUser(userId);
        if (cur == null) {
            throw new NotFoundException("developer config not found");
        }
        String mode = normalizePushMode(pushMode, false);
        devs.updatePushMode(userId, mode);
        invalidateCacheAfterCommit(cur.getAccessKey());
    }

    private void invalidateCacheAfterCommit(String accessKey) {
        if (openApiVerifier != null) {
            TransactionHooks.afterCommit(() -> openApiVerifier.invalidateDeveloperCache(accessKey));
        }
    }

    private static String normalizePushMode(String pushMode, boolean allowDefault) {
        if (pushMode == null || pushMode.isBlank()) {
            if (allowDefault) {
                return "ws";
            }
            throw new BadRequestException("push_mode must be ws|webhook");
        }
        String mode = pushMode.trim();
        if (!"ws".equals(mode) && !"webhook".equals(mode)) {
            throw new BadRequestException("push_mode must be ws|webhook");
        }
        return mode;
    }

    private static String newAppSecret() {
        return "sk_" + randomHex(32);
    }

    private static String randomHex(int bytes) {
        byte[] b = new byte[bytes];
        RNG.nextBytes(b);
        return HexFormat.of().formatHex(b);
    }
}
