-- Doris 归档表 alert_event_detail 保留期清理（默认保留 90 天，可按环境调整 INTERVAL）。
-- 由调度平台（CronJob/Doris Job/运维脚本）按日执行；Doris 不支持行级 TTL 属性，
-- 当前表定义（migrations/doris/V1__alert_event_detail.sql）无时间分区，故采用条件 DELETE 分批清理。
-- 若后续由 biz-security 迁移升级为按 trigger_at 天级动态分区，可改为 DROP PARTITION / dynamic_partition.start。
DELETE FROM alert_event_detail
WHERE trigger_at < DATE_SUB(NOW(), INTERVAL 90 DAY);

-- 可选（需 Doris 2.1+ 且表为 Unique 模型时验证生效）：确认待清理规模
-- SELECT COUNT(*) FROM alert_event_detail WHERE trigger_at < DATE_SUB(NOW(), INTERVAL 90 DAY);
