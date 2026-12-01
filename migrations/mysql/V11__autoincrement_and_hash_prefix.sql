-- V11：主键策略修复（docs/13 附缺陷 3：MAX+1 并发撞键）
-- user / alert_rule / outbox_event 的 id 由应用侧 MAX+1 改为数据库 AUTO_INCREMENT；
-- alert_record.id 已在 V3 改自增，此处对齐其余三表。
-- 注意：MODIFY id 列为自增会重建索引，表小时瞬间完成；生产大表执行前用 pt-osc/gh-ost。

-- 1. user：id 改自增（存量 id 保持不变，自增计数从当前最大值续）
ALTER TABLE `user` MODIFY id BIGINT NOT NULL AUTO_INCREMENT;

-- 2. alert_rule：同上
ALTER TABLE alert_rule MODIFY id BIGINT NOT NULL AUTO_INCREMENT;

-- 3. outbox_event：同上
ALTER TABLE outbox_event MODIFY id BIGINT NOT NULL AUTO_INCREMENT;

-- 4. 旧 SHA-256 密码哈希标记迁移：为存量行补 "sha256:" 前缀，
--    使 BCryptHash.verify 能识别旧格式并在首次登录成功后自动 rehash（见 AuthService.login）。
--    BCrypt 哈希以 "$2" 开头，旧 SHA-256 为 64 位 hex；只更新非 $2 开头的行。
UPDATE `user`
   SET password_hash = CONCAT('sha256:', password_hash)
 WHERE password_hash NOT LIKE '$2%';
