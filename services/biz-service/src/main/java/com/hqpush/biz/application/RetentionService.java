package com.hqpush.biz.application;

import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Service;

import javax.sql.DataSource;

/** 数据生命周期清理（docs/13 §四：alert_record 过期只标状态不删除）。 */
@Service
public class RetentionService {

    private final JdbcTemplate jdbc;

    @Autowired
    public RetentionService(DataSource dataSource) {
        this(new JdbcTemplate(dataSource));
    }

    RetentionService(JdbcTemplate jdbc) {
        this.jdbc = jdbc;
    }

    /**
     * 分批删除超过保留期的 alert_record（按 trigger_at 索引，单批 LIMIT 控制锁窗口）。
     * notify 的 ExpireStale 只标 EXPIRED；本任务负责物理清理，避免表无限增长。
     */
    public int cleanupAlertRecords(int retentionHours, int batchLimit) {
        int hours = Math.max(1, retentionHours);
        int limit = Math.max(1, batchLimit);
        return jdbc.update(
                "DELETE FROM alert_record WHERE id IN ("
                        + "SELECT id FROM alert_record WHERE trigger_at < NOW() - make_interval(hours => ?) LIMIT ?)",
                hours, limit);
    }

    /**
     * 分批清理超过保留期的 radar_trigger_log（V4 idx_radar_log_cleanup 索引，默认 30 天）。
     */
    public int cleanupRadarTriggerLogs(int retentionDays, int batchLimit) {
        int days = Math.max(1, retentionDays);
        int limit = Math.max(1, batchLimit);
        return jdbc.update(
                "DELETE FROM radar_trigger_log WHERE id IN ("
                        + "SELECT id FROM radar_trigger_log "
                        + "WHERE triggered_at < NOW() - make_interval(days => ?) "
                        + "ORDER BY triggered_at LIMIT ?)",
                days, limit);
    }
}
