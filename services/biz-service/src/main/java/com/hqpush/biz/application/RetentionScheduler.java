package com.hqpush.biz.application;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Component;

import java.time.Duration;

/**
 * 数据保留定时任务：每小时清理超过保留期的 alert_record（默认 72h，与 notify 投递保留窗口一致）。
 * 多副本经 Redis 分布式锁单实例执行；分批删除直到不足一批或达到 max-batches。
 */
@Component
public class RetentionScheduler {

    private static final Logger log = LoggerFactory.getLogger(RetentionScheduler.class);
    private static final String LOCK_KEY = "lock:retention:alert_record";

    private final RetentionService retention;
    private final RedisSchedulerLock schedulerLock;
    private final boolean enabled;
    private final int retentionHours;
    private final int batchLimit;
    private final int maxBatches;

    public RetentionScheduler(RetentionService retention, RedisSchedulerLock schedulerLock,
                              @Value("${hq.retention.enabled:true}") boolean enabled,
                              @Value("${hq.retention.alert-record-hours:72}") int retentionHours,
                              @Value("${hq.retention.batch-limit:1000}") int batchLimit,
                              @Value("${hq.retention.max-batches:20}") int maxBatches) {
        this.retention = retention;
        this.schedulerLock = schedulerLock;
        this.enabled = enabled;
        this.retentionHours = retentionHours;
        this.batchLimit = batchLimit;
        this.maxBatches = maxBatches;
    }

    @Scheduled(cron = "0 23 * * * *") // 每小时第 23 分钟，避开整点高峰
    public void cleanupAlertRecords() {
        if (!enabled) {
            return;
        }
        try {
            if (!schedulerLock.tryAcquire(LOCK_KEY, Duration.ofMinutes(10))) {
                return;
            }
            try {
                int total = 0;
                for (int i = 0; i < Math.max(1, maxBatches); i++) {
                    int n = retention.cleanupAlertRecords(retentionHours, batchLimit);
                    total += n;
                    if (n < Math.max(1, batchLimit)) {
                        break;
                    }
                }
                if (total > 0) {
                    log.info("alert_record cleanup deleted {} rows older than {}h", total, retentionHours);
                }
            } finally {
                schedulerLock.release(LOCK_KEY);
            }
        } catch (Exception e) {
            log.error("alert_record cleanup failed", e);
        }
    }
}
