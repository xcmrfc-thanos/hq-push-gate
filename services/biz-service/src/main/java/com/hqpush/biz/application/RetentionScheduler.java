package com.hqpush.biz.application;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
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
    private final int radarLogDays;
    private static final String RADAR_LOG_LOCK_KEY = "lock:retention:radar_trigger_log";

    public RetentionScheduler(RetentionService retention, RedisSchedulerLock schedulerLock,
                              boolean enabled, int retentionHours, int batchLimit, int maxBatches) {
        this(retention, schedulerLock, enabled, retentionHours, batchLimit, maxBatches, 30);
    }

    @Autowired
    public RetentionScheduler(RetentionService retention, RedisSchedulerLock schedulerLock,
                              @Value("${hq.retention.enabled:true}") boolean enabled,
                              @Value("${hq.retention.alert-record-hours:72}") int retentionHours,
                              @Value("${hq.retention.batch-limit:1000}") int batchLimit,
                              @Value("${hq.retention.max-batches:20}") int maxBatches,
                              @Value("${hq.retention.radar-log-days:30}") int radarLogDays) {
        this.retention = retention;
        this.schedulerLock = schedulerLock;
        this.enabled = enabled;
        this.retentionHours = retentionHours;
        this.batchLimit = batchLimit;
        this.maxBatches = maxBatches;
        this.radarLogDays = Math.max(1, radarLogDays);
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

    @Scheduled(cron = "0 27 * * * *") // 每小时第 27 分钟，清理 radar_trigger_log（默认 30 天）
    public void cleanupRadarTriggerLogs() {
        if (!enabled) {
            return;
        }
        try {
            if (!schedulerLock.tryAcquire(RADAR_LOG_LOCK_KEY, Duration.ofMinutes(10))) {
                return;
            }
            try {
                int total = 0;
                for (int i = 0; i < Math.max(1, maxBatches); i++) {
                    int n = retention.cleanupRadarTriggerLogs(radarLogDays, batchLimit);
                    total += n;
                    if (n < Math.max(1, batchLimit)) {
                        break;
                    }
                }
                if (total > 0) {
                    log.info("radar_trigger_log cleanup deleted {} rows older than {}d", total, radarLogDays);
                }
            } finally {
                schedulerLock.release(RADAR_LOG_LOCK_KEY);
            }
        } catch (Exception e) {
            log.error("radar_trigger_log cleanup failed", e);
        }
    }
}
