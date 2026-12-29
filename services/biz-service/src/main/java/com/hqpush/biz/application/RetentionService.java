package com.hqpush.biz.application;

import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Service;

import javax.sql.DataSource;

/**
 * 历史流水数据保留清理服务（分批有序删除 {@code alert_record}、{@code radar_trigger_log} 与 {@code open_usage_log}）。
 */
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

    /** 分批清理超过保留小时数的 {@code alert_record}（按 {@code trigger_at} 排序避免长锁与乱序扫描）。 */
    public int cleanupAlertRecords(int retentionHours, int batchLimit) {
        int hours = Math.max(1, retentionHours);
        int limit = Math.max(1, batchLimit);
        return jdbc.update(
                "DELETE FROM alert_record WHERE id IN ("
                        + "SELECT id FROM alert_record "
                        + "WHERE trigger_at < NOW() - make_interval(hours => ?) "
                        + "ORDER BY trigger_at LIMIT ?)",
                hours, limit);
    }

    /** 分批清理超过保留天数的 {@code radar_trigger_log}（按 {@code triggered_at} 排序）。 */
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

    /** 分批清理超过保留天数的 {@code open_usage_log}（按 {@code created_at} 排序）。 */
    public int cleanupOpenUsageLogs(int retentionDays, int batchLimit) {
        int days = Math.max(1, retentionDays);
        int limit = Math.max(1, batchLimit);
        return jdbc.update(
                "DELETE FROM open_usage_log WHERE id IN ("
                        + "SELECT id FROM open_usage_log "
                        + "WHERE created_at < NOW() - make_interval(days => ?) "
                        + "ORDER BY created_at LIMIT ?)",
                days, limit);
    }
}
