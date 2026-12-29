package com.hqpush.biz.infrastructure.persistence;

import com.hqpush.biz.domain.AlertRule;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Options;
import org.apache.ibatis.annotations.Param;
import org.apache.ibatis.annotations.Select;
import org.apache.ibatis.annotations.Insert;

import java.util.List;

/**
 * 预警规则持久化 Mapper（对应 {@code alert_rule} 表，PostgreSQL 18）。
 */
@Mapper
public interface AlertRuleMapper {

    String COLS = "id, user_id AS userId, market, symbol, rule_type AS ruleType, "
            + "\"condition\"::text AS condition, cooldown_sec AS cooldownSec, status, version, "
            + "channel_prefer AS channelPrefer, source, subscribe_key AS subscribeKey, "
            + "endpoint_ids_json::text AS endpointIdsJson";

    @Select("SELECT " + COLS + " FROM alert_rule WHERE id = #{id}")
    AlertRule findById(@Param("id") String id);

    @Select("SELECT " + COLS + " FROM alert_rule WHERE user_id = #{userId} "
            + "ORDER BY id DESC LIMIT #{limit} OFFSET #{offset}")
    List<AlertRule> listByUserPaged(@Param("userId") String userId,
                                    @Param("limit") int limit,
                                    @Param("offset") int offset);

    @Insert("INSERT INTO alert_rule (user_id, market, symbol, rule_type, \"condition\", cooldown_sec, "
            + "status, version, channel_prefer, source, endpoint_ids_json) "
            + "VALUES (#{userId}, #{market}, #{symbol}, #{ruleType}, CAST(#{condition} AS jsonb), #{cooldownSec}, "
            + "#{status}, #{version}, #{channelPrefer}, COALESCE(#{source}, 'h5'), CAST(#{endpointIdsJson} AS jsonb))")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insert(AlertRule rule);

    @Select("UPDATE alert_rule SET \"condition\" = CAST(#{condition} AS jsonb), cooldown_sec = #{cooldownSec}, "
            + "rule_type = #{ruleType}, channel_prefer = #{channelPrefer}, "
            + "endpoint_ids_json = CAST(#{endpointIdsJson} AS jsonb), version = version + 1 "
            + "WHERE id = #{id} AND user_id = #{userId} RETURNING version")
    @Options(flushCache = Options.FlushCachePolicy.TRUE, useCache = false)
    Long updateReturningVersion(AlertRule rule);

    @Select("UPDATE alert_rule SET status = #{status}, version = version + 1 "
            + "WHERE id = #{id} AND user_id = #{userId} RETURNING version")
    @Options(flushCache = Options.FlushCachePolicy.TRUE, useCache = false)
    Long updateStatus(@Param("id") String id, @Param("userId") String userId, @Param("status") int status);

    @Select("SELECT " + COLS + " FROM alert_rule "
            + "WHERE user_id = #{userId} AND id = ANY(CAST(#{ids} AS uuid[]))")
    List<AlertRule> findByIdsAndUser(@Param("userId") String userId, @Param("ids") String ids);

    @Select("UPDATE alert_rule SET status = #{status}, version = version + 1 "
            + "WHERE user_id = #{userId} AND id = ANY(CAST(#{ids} AS uuid[])) RETURNING " + COLS)
    @Options(flushCache = Options.FlushCachePolicy.TRUE, useCache = false)
    List<AlertRule> batchUpdateStatus(@Param("userId") String userId,
                                      @Param("ids") String ids,
                                      @Param("status") int status);

    @Select("DELETE FROM alert_rule WHERE id = #{id} AND user_id = #{userId} RETURNING version")
    @Options(flushCache = Options.FlushCachePolicy.TRUE, useCache = false)
    Long deleteReturningVersion(@Param("id") String id, @Param("userId") String userId);

    /** 配额串行化：事务内锁定用户行，防止并发创建绕过订阅配额。 */
    @Select("SELECT id FROM \"user\" WHERE id = #{userId} FOR UPDATE")
    String lockUser(@Param("userId") String userId);

    @Select("SELECT COUNT(*) FROM alert_rule WHERE user_id = #{userId} AND status = 1")
    int countActiveByUser(@Param("userId") String userId);

    @Insert("INSERT INTO alert_rule (user_id, market, symbol, rule_type, \"condition\", "
            + "cooldown_sec, status, version, channel_prefer, source, subscribe_key, endpoint_ids_json) "
            + "VALUES (#{userId}, #{market}, #{symbol}, #{ruleType}, CAST(#{condition} AS jsonb), "
            + "#{cooldownSec}, 1, #{version}, #{channelPrefer}, #{source}, #{subscribeKey}, "
            + "CAST(#{endpointIdsJson} AS jsonb))")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insertSubscribe(AlertRule rule);

    @Select("SELECT " + COLS + " FROM alert_rule WHERE subscribe_key = #{subscribeKey}")
    AlertRule findBySubscribeKey(@Param("subscribeKey") String subscribeKey);

    @Select("SELECT " + COLS + " FROM alert_rule WHERE user_id = #{userId} AND source = #{source} AND status = 1 "
            + "ORDER BY id DESC LIMIT 500")
    List<AlertRule> listActiveBySource(@Param("userId") String userId, @Param("source") String source);
}
