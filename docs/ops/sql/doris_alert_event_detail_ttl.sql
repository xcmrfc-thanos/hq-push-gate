-- Doris 归档表 alert_event_detail 保留期清理（默认保留 90 天，可按环境调整 INTERVAL）。
-- 由调度平台（CronJob/Doris Job/运维脚本）按日执行；Doris 不支持行级 TTL 属性，
-- 当前表定义（migrations/doris/0001_alert_event_detail.sql）已启用按 trigger_at 天级动态分区（start=-90），
-- 正常情况下由 Doris 自动淘汰超期分区；若存量表尚未启用动态分区，可执行下方条件 DELETE 分批清理。
DELETE FROM alert_event_detail
WHERE trigger_at < DATE_SUB(NOW(), INTERVAL 90 DAY);

-- 可选（需 Doris 2.1+ 且表为 Unique 模型时验证生效）：确认待清理规模
-- SELECT COUNT(*) FROM alert_event_detail WHERE trigger_at < DATE_SUB(NOW(), INTERVAL 90 DAY);
