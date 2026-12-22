package com.hqpush.biz.domain;

import org.apache.ibatis.annotations.*;

import java.util.List;

/** 多端点 Hook Mapper（user_webhook_endpoint，V13；docs/14 P3-1）。 */
@Mapper
public interface WebhookEndpointMapper {

    String COLS = "id, user_id AS userId, name, endpoint_type AS endpointType, url, secret, "
            + "template_body AS templateBody, trading_hours_only AS tradingHoursOnly, enabled, "
            + "created_at AS createdAt, updated_at AS updatedAt";

    @Select("SELECT " + COLS + " FROM user_webhook_endpoint WHERE user_id = #{userId} ORDER BY id DESC LIMIT 50")
    List<WebhookEndpoint> listByUser(@Param("userId") String userId);

    @Select("SELECT " + COLS + " FROM user_webhook_endpoint WHERE id = #{id}")
    WebhookEndpoint findById(@Param("id") String id);

    /** 单次查询校验归属与启用状态（消除逐 ID N+1；ids 为 PostgreSQL uuid[] 字面量）。 */
    @Select("SELECT " + COLS + " FROM user_webhook_endpoint "
            + "WHERE user_id = #{userId} AND enabled = 1 AND id = ANY(#{ids})")
    List<WebhookEndpoint> findOwnedEnabledByIds(@Param("userId") String userId, @Param("ids") String ids);

    @Select("SELECT COUNT(*) FROM user_webhook_endpoint WHERE user_id = #{userId}")
    int countByUser(@Param("userId") String userId);

    @Insert("INSERT INTO user_webhook_endpoint (user_id, name, endpoint_type, url, secret, "
            + "template_body, trading_hours_only, enabled) "
            + "VALUES (#{userId}, #{name}, #{endpointType}, #{url}, #{secret}, "
            + "#{templateBody}, #{tradingHoursOnly}, 1)")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insert(WebhookEndpoint ep);

    @Update("UPDATE user_webhook_endpoint SET name = #{name}, endpoint_type = #{endpointType}, "
            + "url = #{url}, secret = #{secret}, template_body = #{templateBody}, "
            + "trading_hours_only = #{tradingHoursOnly}, enabled = #{enabled} "
            + "WHERE id = #{id} AND user_id = #{userId}")
    int update(WebhookEndpoint ep);

    @Delete("DELETE FROM user_webhook_endpoint WHERE id = #{id} AND user_id = #{userId}")
    int delete(@Param("id") String id, @Param("userId") String userId);

    /** 存量明文端点 secret（主密钥轮换/收口时回填为 v1: 密文）。 */
    @Select("SELECT " + COLS + " FROM user_webhook_endpoint WHERE secret IS NOT NULL AND secret <> '' "
            + "AND secret NOT LIKE 'v1:%'")
    List<WebhookEndpoint> findPlaintextSecrets();

    @Update("UPDATE user_webhook_endpoint SET secret = #{secret}, updated_at = NOW() "
            + "WHERE id = #{id} AND secret IS NOT NULL AND secret NOT LIKE 'v1:%'")
    int updateSecretIfPlaintext(@Param("id") String id, @Param("secret") String secret);

    /** 配额串行化：事务内对 "user" 行加锁，防并发创建端点绕过 20 条上限。 */
    @Select("SELECT id FROM \"user\" WHERE id = #{userId} FOR UPDATE")
    String lockUser(@Param("userId") String userId);
}
