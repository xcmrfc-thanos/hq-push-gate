package com.hqpush.biz.infrastructure.persistence;

import com.hqpush.biz.domain.WebhookEndpoint;
import org.apache.ibatis.annotations.Delete;
import org.apache.ibatis.annotations.Insert;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Options;
import org.apache.ibatis.annotations.Param;
import org.apache.ibatis.annotations.Select;
import org.apache.ibatis.annotations.Update;

import java.util.List;

/**
 * 多端点 Webhook/IM 配置 Mapper（对应 {@code user_webhook_endpoint} 表，原生 BOOLEAN + JSONB）。
 */
@Mapper
public interface WebhookEndpointMapper {

    String COLS = "id, user_id AS userId, name, endpoint_type AS endpointType, url, secret, "
            + "template_body AS templateBody, trading_hours_only AS tradingHoursOnly, "
            + "COALESCE(quiet_hours_json::text, '') AS quietHoursJson, "
            + "COALESCE(batch_window_sec, 0) AS batchWindowSec, "
            + "COALESCE(health_status, 'healthy') AS healthStatus, "
            + "COALESCE(consecutive_failures, 0) AS consecutiveFailures, "
            + "last_error_at AS lastErrorAt, enabled, "
            + "created_at AS createdAt, updated_at AS updatedAt";

    @Select("SELECT " + COLS + " FROM user_webhook_endpoint WHERE user_id = #{userId} ORDER BY id DESC LIMIT 50")
    List<WebhookEndpoint> listByUser(@Param("userId") String userId);

    @Select("SELECT " + COLS + " FROM user_webhook_endpoint WHERE id = #{id}")
    WebhookEndpoint findById(@Param("id") String id);

    /** 单次批量查询校验归属与启用状态（{@code ids} 为 PostgreSQL {@code uuid[]} 字面量）。 */
    @Select("SELECT " + COLS + " FROM user_webhook_endpoint "
            + "WHERE user_id = #{userId} AND enabled = TRUE AND id = ANY(CAST(#{ids} AS uuid[]))")
    List<WebhookEndpoint> findOwnedEnabledByIds(@Param("userId") String userId, @Param("ids") String ids);

    @Select("SELECT COUNT(*) FROM user_webhook_endpoint WHERE user_id = #{userId}")
    int countByUser(@Param("userId") String userId);

    @Insert("INSERT INTO user_webhook_endpoint (user_id, name, endpoint_type, url, secret, "
            + "template_body, trading_hours_only, quiet_hours_json, batch_window_sec, "
            + "health_status, consecutive_failures, enabled) "
            + "VALUES (#{userId}, #{name}, #{endpointType}, #{url}, #{secret}, "
            + "#{templateBody}, #{tradingHoursOnly}, CAST(#{quietHoursJson} AS jsonb), #{batchWindowSec}, "
            + "#{healthStatus}, #{consecutiveFailures}, TRUE)")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insert(WebhookEndpoint ep);

    @Update("UPDATE user_webhook_endpoint SET name = #{name}, endpoint_type = #{endpointType}, "
            + "url = #{url}, secret = #{secret}, template_body = #{templateBody}, "
            + "trading_hours_only = #{tradingHoursOnly}, quiet_hours_json = CAST(#{quietHoursJson} AS jsonb), "
            + "batch_window_sec = #{batchWindowSec}, health_status = COALESCE(#{healthStatus}, health_status), "
            + "consecutive_failures = #{consecutiveFailures}, last_error_at = #{lastErrorAt}, "
            + "enabled = #{enabled} "
            + "WHERE id = #{id} AND user_id = #{userId}")
    int update(WebhookEndpoint ep);

    @Update("UPDATE user_webhook_endpoint SET health_status = 'healthy', consecutive_failures = 0, "
            + "last_error_at = NULL, updated_at = NOW() "
            + "WHERE id = #{id} AND user_id = #{userId}")
    int markHealthy(@Param("id") String id, @Param("userId") String userId);

    @Delete("DELETE FROM user_webhook_endpoint WHERE id = #{id} AND user_id = #{userId}")
    int delete(@Param("id") String id, @Param("userId") String userId);

    @Select("SELECT id FROM \"user\" WHERE id = #{userId} FOR UPDATE")
    String lockUser(@Param("userId") String userId);
}
