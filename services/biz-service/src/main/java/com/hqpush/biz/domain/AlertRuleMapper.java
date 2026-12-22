package com.hqpush.biz.domain;

import org.apache.ibatis.annotations.*;

import java.util.List;

/**
 * 预警规则 Mapper（alert_rule 表 + outbox_event 同事务写入，PostgreSQL 18）。
 *
 * 主键策略：alert_rule.id 和 outbox_event.id 使用 UUID DEFAULT uuidv7()，
 * MyBatis useGeneratedKeys=true + keyColumn="id" 回填主键（String）。
 * 配额串行化：lockUser 在事务内对 "user" 行加 FOR UPDATE，防止同用户并发建规则竞争。
 */
@Mapper
public interface AlertRuleMapper {

    String COLS = "id, user_id AS userId, market, symbol, rule_type AS ruleType, " +
            "\"condition\" AS condition, cooldown_sec AS cooldownSec, status, version, " +
            "channel_prefer AS channelPrefer, source, subscribe_key AS subscribeKey, " +
            "endpoint_ids_json::text AS endpointIdsJson";

    @Select("SELECT " + COLS + " FROM alert_rule WHERE id = #{id}")
    AlertRule findById(@Param("id") String id);

    /** 保留原签名（向后兼容 PrivacyService 等既有调用方）。 */
    @Select("SELECT " + COLS + " FROM alert_rule WHERE user_id = #{userId} ORDER BY id DESC LIMIT 200")
    List<AlertRule> listByUser(@Param("userId") String userId);

    /** 分页版本（向后兼容新增）：按 limit/offset 拉取当前用户规则。 */
    @Select("SELECT " + COLS + " FROM alert_rule WHERE user_id = #{userId} "
            + "ORDER BY id DESC LIMIT #{limit} OFFSET #{offset}")
    List<AlertRule> listByUserPaged(@Param("userId") String userId,
                                    @Param("limit") int limit,
                                    @Param("offset") int offset);

    @Insert("INSERT INTO alert_rule (user_id, market, symbol, rule_type, \"condition\", cooldown_sec, " +
            "status, version, channel_prefer, endpoint_ids_json) " +
            "VALUES (#{userId}, #{market}, #{symbol}, #{ruleType}, CAST(#{condition} AS jsonb), #{cooldownSec}, " +
            "#{status}, #{version}, #{channelPrefer}, CAST(#{endpointIdsJson} AS jsonb))")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insert(AlertRule rule);

    @Select("UPDATE alert_rule SET \"condition\" = CAST(#{condition} AS jsonb), cooldown_sec = #{cooldownSec}, " +
            "rule_type = #{ruleType}, market = #{market}, symbol = #{symbol}, " +
            "channel_prefer = #{channelPrefer}, endpoint_ids_json = CAST(#{endpointIdsJson} AS jsonb), " +
            "version = version + 1 WHERE id = #{id} AND user_id = #{userId} RETURNING version")
    @Options(flushCache = Options.FlushCachePolicy.TRUE, useCache = false)
    Long updateReturningVersion(AlertRule rule);

    @Select("UPDATE alert_rule SET status = #{status}, version = version + 1 " +
            "WHERE id = #{id} AND user_id = #{userId} RETURNING version")
    @Options(flushCache = Options.FlushCachePolicy.TRUE, useCache = false)
    Long updateStatus(@Param("id") String id, @Param("userId") String userId, @Param("status") int status);

    /** 删除规则并按 user_id 兜底归属；返回被删行版本（调用方据此递增 outbox 版本）。 */
    @Select("DELETE FROM alert_rule WHERE id = #{id} AND user_id = #{userId} RETURNING version")
    @Options(flushCache = Options.FlushCachePolicy.TRUE, useCache = false)
    Long deleteReturningVersion(@Param("id") String id, @Param("userId") String userId);

    /** 配额串行化：在事务内对 "user" 行加行锁，同一用户的并发建规则请求串行执行（防 COUNT-then-INSERT 竞争）。 */
    @Select("SELECT id FROM \"user\" WHERE id = #{userId} FOR UPDATE")
    String lockUser(@Param("userId") String userId);

    @Select("SELECT COUNT(*) FROM alert_rule WHERE user_id = #{userId} AND status = 1")
    int countActiveByUser(@Param("userId") String userId);

    // ---- 订阅糖衣（docs/10 §3.3/§11.5：source=api 的 alert_rule 投影）----

    @Insert("INSERT INTO alert_rule (user_id, market, symbol, rule_type, \"condition\", " +
            "cooldown_sec, status, version, channel_prefer, source, subscribe_key, endpoint_ids_json) " +
            "VALUES (#{userId}, #{market}, #{symbol}, #{ruleType}, CAST(#{condition} AS jsonb), " +
            "#{cooldownSec}, 1, #{version}, #{channelPrefer}, #{source}, #{subscribeKey}, " +
            "CAST(#{endpointIdsJson} AS jsonb))")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insertSubscribe(AlertRule rule);

    @Select("SELECT " + COLS + " FROM alert_rule WHERE subscribe_key = #{subscribeKey}")
    AlertRule findBySubscribeKey(@Param("subscribeKey") String subscribeKey);

    @Select("SELECT " + COLS + " FROM alert_rule WHERE user_id = #{userId} AND source = #{source} AND status = 1 "
            + "ORDER BY id DESC LIMIT 500")
    List<AlertRule> listActiveBySource(@Param("userId") String userId, @Param("source") String source);

    // ---- outbox：与规则变更同一事务，由 outbox-publisher 发布 rule_bcast ----

    @Insert("INSERT INTO outbox_event (aggregate_type, aggregate_id, event_type, event_key, payload, " +
            "status, retry_count, next_retry_at) " +
            "VALUES ('RULE', #{aggregateId}, #{eventType}, #{eventKey}, CAST(#{payload} AS jsonb), 'PENDING', 0, NOW())")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insertOutbox(OutboxEvent event);
}
