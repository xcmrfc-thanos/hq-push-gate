package com.hqpush.biz.application;

import com.hqpush.biz.infrastructure.redis.DistributedLockTemplate;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Component;

import java.time.Duration;
import java.util.function.IntSupplier;

/**
 * 数据生命周期定时清理调度器：基于 {@link DistributedLockTemplate} 单副本分批清理历史流水表。
 */
@Component
public class RetentionScheduler {

    private static final Logger log = LoggerFactory.getLogger(RetentionScheduler.class);
    private static final String ALERT_RECORD_LOCK = "lock:retention:alert_record";
    private static final String RADAR_LOG_LOCK = "lock:retention:radar_trigger_log";
    private static final String OPEN_USAGE_LOCK = "lock:retention:open_usage_log";

    private final RetentionService retention;
    private final DistributedLockTemplate lockTemplate;
    private final boolean enabled;
    private final int alertRecordHours;
    private final int radarLogDays;
    private final int openUsageDays;
    private final int batchLimit;
    private final int maxBatches;

    public RetentionScheduler(RetentionService retention,
                              DistributedLockTemplate lockTemplate,
                              @Value("${hq.retention.enabled:true}") boolean enabled,
                              @Value("${hq.retention.alert-record-hours:72}") int alertRecordHours,
                              @Value("${hq.retention.batch-limit:1000}") int batchLimit,
                              @Value("${hq.retention.max-batches:20}") int maxBatches,
                              @Value("${hq.retention.radar-log-days:30}") int radarLogDays,
                              @Value("${hq.retention.open-usage-days:30}") int openUsageDays) {
        this.retention = retention;
        this.lockTemplate = lockTemplate;
        this.enabled = enabled;
        this.alertRecordHours = Math.max(1, alertRecordHours);
        this.batchLimit = Math.max(1, batchLimit);
        this.maxBatches = Math.max(1, maxBatches);
        this.radarLogDays = Math.max(1, radarLogDays);
        this.openUsageDays = Math.max(1, openUsageDays);
    }

    @Scheduled(cron = "0 23 * * * *")
    public void cleanupAlertRecords() {
        runBatched(ALERT_RECORD_LOCK, "alert_record", alertRecordHours + "h",
                () -> retention.cleanupAlertRecords(alertRecordHours, batchLimit));
    }

    @Scheduled(cron = "0 27 * * * *")
    public void cleanupRadarTriggerLogs() {
        runBatched(RADAR_LOG_LOCK, "radar_trigger_log", radarLogDays + "d",
                () -> retention.cleanupRadarTriggerLogs(radarLogDays, batchLimit));
    }

    @Scheduled(cron = "0 31 * * * *")
    public void cleanupOpenUsageLogs() {
        runBatched(OPEN_USAGE_LOCK, "open_usage_log", openUsageDays + "d",
                () -> retention.cleanupOpenUsageLogs(openUsageDays, batchLimit));
    }

    private void runBatched(String lockKey, String table, String windowLabel, IntSupplier batchRunner) {
        if (!enabled) {
            return;
        }
        lockTemplate.executeScheduled(lockKey, Duration.ofMinutes(10), "retention." + table, () -> {
            int total = 0;
            for (int i = 0; i < maxBatches; i++) {
                int n = batchRunner.getAsInt();
                total += n;
                if (n < batchLimit) {
                    break;
                }
            }
            if (total > 0) {
                log.info("{} cleanup deleted {} rows older than {}", table, total, windowLabel);
            }
        });
    }
}
