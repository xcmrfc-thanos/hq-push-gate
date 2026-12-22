package com.hqpush.biz.application;

import org.junit.jupiter.api.Test;
import org.mockito.Mockito;
import org.springframework.jdbc.core.JdbcTemplate;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class RetentionServiceTest {

    @Test
    void cleanupDeletesAlertRecordRowsOlderThanRetentionInBatches() {
        JdbcTemplate jdbc = Mockito.mock(JdbcTemplate.class);
        when(jdbc.update(contains("DELETE FROM alert_record"), eq(72), eq(1000))).thenReturn(37);
        RetentionService svc = new RetentionService(jdbc);
        assertEquals(37, svc.cleanupAlertRecords(72, 1000));
        verify(jdbc).update(argThat(sql -> sql.contains("trigger_at < NOW() - make_interval(hours => ?)")), eq(72), eq(1000));
    }

    @Test
    void clampsInvalidRetentionAndBatch() {
        JdbcTemplate jdbc = Mockito.mock(JdbcTemplate.class);
        when(jdbc.update(anyString(), any(Object[].class))).thenReturn(0);
        RetentionService svc = new RetentionService(jdbc);
        svc.cleanupAlertRecords(0, 0);
        verify(jdbc).update(anyString(), eq(1), eq(1));
    }



    @Test
    void cleanupRadarTriggerLogsUsesRetentionDaysAndBatchLimit() {
        JdbcTemplate jdbc = Mockito.mock(JdbcTemplate.class);
        when(jdbc.update(contains("DELETE FROM radar_trigger_log"), eq(30), eq(500))).thenReturn(12);
        RetentionService svc = new RetentionService(jdbc);
        assertEquals(12, svc.cleanupRadarTriggerLogs(30, 500));
        verify(jdbc).update(argThat(sql -> sql.contains("radar_trigger_log")
                && sql.contains("triggered_at < NOW() - make_interval(days => ?)")), eq(30), eq(500));
    }
}
