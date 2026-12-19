package com.hqpush.biz.application;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Component;

import java.time.Duration;

/** 商业化定时任务（docs/12 §2.2 B19 收尾）：到期套餐自动降级。
 *  每小时扫描一次过期非 free 套餐 → 降 free + 审计留痕。 */
@Component
public class CommerceScheduler {

    private static final Logger log = LoggerFactory.getLogger(CommerceScheduler.class);

    private final CommerceService commerce;
    private final RedisSchedulerLock schedulerLock;

    public CommerceScheduler(CommerceService commerce, RedisSchedulerLock schedulerLock) {
        this.commerce = commerce;
        this.schedulerLock = schedulerLock;
    }

    @Scheduled(cron = "0 7 * * * *") // 每小时第 7 分钟（避开整点高峰）
    public void expireDowngrade() {
        String lockKey = "lock:commerce:expire";
        try {
            if (!schedulerLock.tryAcquire(lockKey, Duration.ofMinutes(5))) {
                return; // 其他副本正在执行
            }
            try {
                int n = commerce.expireOverdue();
                if (n > 0) {
                    log.info("expire downgrade: {} users -> free", n);
                }
            } finally {
                schedulerLock.release(lockKey);
            }
        } catch (Exception e) {
            log.error("expire downgrade failed", e);
        }
    }
}
