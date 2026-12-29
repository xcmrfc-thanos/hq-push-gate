package com.hqpush.biz.application;

import com.hqpush.biz.infrastructure.redis.DistributedLockTemplate;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Component;

import java.time.Duration;

/**
 * 商业化到期降级定时任务：通过 {@link DistributedLockTemplate} 保证多副本下仅单实例执行。
 */
@Component
public class CommerceScheduler {

    private static final Logger log = LoggerFactory.getLogger(CommerceScheduler.class);
    private static final String LOCK_KEY = "lock:commerce:expire";

    private final CommerceService commerce;
    private final DistributedLockTemplate lockTemplate;

    public CommerceScheduler(CommerceService commerce, DistributedLockTemplate lockTemplate) {
        this.commerce = commerce;
        this.lockTemplate = lockTemplate;
    }

    @Scheduled(cron = "0 7 * * * *")
    public void expireDowngrade() {
        lockTemplate.executeScheduled(LOCK_KEY, Duration.ofMinutes(5), "commerce.expireDowngrade", () -> {
            int n = commerce.expireOverdue();
            if (n > 0) {
                log.info("expire downgrade completed count={}", n);
            }
        });
    }
}
