package com.hqpush.biz.application;

import com.hqpush.biz.infrastructure.redis.DistributedLockTemplate;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;
import org.springframework.jdbc.core.JdbcTemplate;

import java.time.Duration;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** RetentionService 与 RetentionScheduler 单测：三表清理均带 ORDER BY 并复用分布式锁模板。 */
class RetentionServiceTest {

    @Test
    void allThreeCleanupQueriesIncludeOrderByAndLimit() {
        JdbcTemplate jdbc = Mockito.mock(JdbcTemplate.class);
        when(jdbc.update(anyString(), anyInt(), anyInt())).thenReturn(10);
        RetentionService svc = new RetentionService(jdbc);

        assertEquals(10, svc.cleanupAlertRecords(72, 1000));
        verify(jdbc).update(argThat(sql -> sql.contains("DELETE FROM alert_record")
                && sql.contains("ORDER BY trigger_at LIMIT ?")), eq(72), eq(1000));

        assertEquals(10, svc.cleanupRadarTriggerLogs(30, 500));
        verify(jdbc).update(argThat(sql -> sql.contains("DELETE FROM radar_trigger_log")
                && sql.contains("ORDER BY triggered_at LIMIT ?")), eq(30), eq(500));

        assertEquals(10, svc.cleanupOpenUsageLogs(30, 500));
        verify(jdbc).update(argThat(sql -> sql.contains("DELETE FROM open_usage_log")
                && sql.contains("ORDER BY created_at LIMIT ?")), eq(30), eq(500));
    }

    @Test
    void schedulerCleansOpenUsageLogsViaDistributedLockTemplate() {
        RetentionService retention = mock(RetentionService.class);
        DistributedLockTemplate lock = mock(DistributedLockTemplate.class);
        doAnswer(inv -> {
            inv.<Runnable>getArgument(3).run();
            return null;
        }).when(lock).executeScheduled(anyString(), any(Duration.class), anyString(), any(Runnable.class));
        when(retention.cleanupOpenUsageLogs(30, 100)).thenReturn(100, 15);

        RetentionScheduler scheduler = new RetentionScheduler(retention, lock, true, 72, 100, 5, 30, 30);
        scheduler.cleanupOpenUsageLogs();

        verify(lock).executeScheduled(eq("lock:retention:open_usage_log"), eq(Duration.ofMinutes(10)),
                eq("retention.open_usage_log"), any(Runnable.class));
        verify(retention, times(2)).cleanupOpenUsageLogs(30, 100);
    }
}
