package com.hqpush.biz.domain;

import org.apache.ibatis.annotations.*;

import java.util.List;

/**
 * 预警规则 Mapper（alert_rule 表 + outbox_event 同事务写入，docs/08 §7.2）。
 *
 * 主键策略修复（缺陷 3）：alert_rule.id 和 outbox_event.id 改为 AUTO_INCREMENT（V11 迁移）。
 * INSERT 不再传 id，MyBatis useGeneratedKeys=true 回填自增 id。
 * 配额串行化修复（缺陷 4）：lockUser 在事务内对 user 行加 FOR UPDATE，让同用户的建规则请求串行。
 */
@Mapper
public interface AlertRuleMapper {

    @Select("SELECT id, user_id AS userId, market, symbol, rule_type AS ruleType, " +
            "`condition` AS `condition`, cooldown_sec AS cooldownSec, status, version " +
            "FROM alert_rule WHERE id = #{id}")
    AlertRule findById(@Param("id") long id);

    @Select("SELECT id, user_id AS userId, market, symbol, rule_type AS ruleType, " +
            "`condition` AS `condition`, cooldown_sec AS cooldownSec, status, version " +
            "FROM alert_rule WHERE user_id = #{userId} ORDER BY id DESC LIMIT 200")
    List<AlertRule> listByUser(@Param("userId") long userId);

    @Insert("INSERT INTO alert_rule (user_id, market, symbol, rule_type, `condition`, cooldown_sec, status, version) " +
            "VALUES (#{userId}, #{market}, #{symbol}, #{ruleType}, #{condition}, #{cooldownSec}, 1, 1)")
    @Options(useGeneratedKeys = true, keyProperty = "id")
    int insert(AlertRule rule);

    @Update("UPDATE alert_rule SET `condition` = #{condition}, cooldown_sec = #{cooldownSec}, " +
            "version = version + 1 WHERE id = #{id}")
    int update(AlertRule rule);

    @Update("UPDATE alert_rule SET status = #{status}, version = version + 1 WHERE id = #{id}")
    int updateStatus(@Param("id") long id, @Param("status") int status);

    @Delete("DELETE FROM alert_rule WHERE id = #{id}")
    int delete(@Param("id") long id);

    /** 配额串行化：在事务内对 user 行加行锁，同一用户的并发建规则请求串行执行（防 COUNT-then-INSERT 竞争）。 */
    @Select("SELECT id FROM `user` WHERE id = #{userId} FOR UPDATE")
    Long lockUser(@Param("userId") long userId);

    @Select("SELECT COUNT(*) FROM alert_rule WHERE user_id = #{userId} AND status = 1")
    int countActiveByUser(@Param("userId") long userId);

    // ---- 订阅糖衣（docs/10 §3.3/§11.5：source=api 的 alert_rule 投影）----

    @Insert("INSERT INTO alert_rule (user_id, market, symbol, rule_type, `condition`, " +
            "cooldown_sec, status, version, channel_prefer, source, subscribe_key) " +
            "VALUES (#{userId}, #{market}, #{symbol}, #{ruleType}, #{condition}, " +
            "#{cooldownSec}, 1, #{version}, #{channelPrefer}, #{source}, #{subscribeKey})")
    @Options(useGeneratedKeys = true, keyProperty = "id")
    int insertSubscribe(AlertRule rule);

    @Select("SELECT id, user_id AS userId, market, symbol, rule_type AS ruleType, " +
            "`condition` AS `condition`, cooldown_sec AS cooldownSec, status, version, " +
            "channel_prefer AS channelPrefer, source, subscribe_key " +
            "FROM alert_rule WHERE subscribe_key = #{subscribeKey}")
    AlertRule findBySubscribeKey(@Param("subscribeKey") String subscribeKey);

    @Select("SELECT id, user_id AS userId, market, symbol, rule_type AS ruleType, " +
            "`condition` AS `condition`, cooldown_sec AS cooldownSec, status, version, " +
            "channel_prefer AS channelPrefer, source, subscribe_key " +
            "FROM alert_rule WHERE user_id = #{userId} AND source = #{source} AND status = 1 " +
            "ORDER BY id DESC LIMIT 500")
    java.util.List<AlertRule> listActiveBySource(@Param("userId") long userId, @Param("source") String source);

    // ---- outbox：与规则变更同一事务，由 outbox-publisher 发布 rule_bcast ----

    @Insert("INSERT INTO outbox_event (aggregate_type, aggregate_id, event_type, event_key, payload, " +
            "status, retry_count, next_retry_at) " +
            "VALUES ('RULE', #{aggregateId}, #{eventType}, #{eventKey}, #{payload}, 'PENDING', 0, NOW(3))")
    @Options(useGeneratedKeys = true, keyProperty = "id")
    int insertOutbox(OutboxEvent event);
}
