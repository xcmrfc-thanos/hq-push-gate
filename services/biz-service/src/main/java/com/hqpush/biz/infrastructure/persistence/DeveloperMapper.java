package com.hqpush.biz.infrastructure.persistence;

import com.hqpush.biz.domain.DeveloperConfig;
import org.apache.ibatis.annotations.Insert;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Param;
import org.apache.ibatis.annotations.Select;
import org.apache.ibatis.annotations.Update;

/**
 * 开发者开放平台配置 Mapper（对应 {@code api_developer_config} 表，原生 BOOLEAN 列）。
 */
@Mapper
public interface DeveloperMapper {

    String COLS = "user_id AS userId, access_key AS accessKey, app_secret AS appSecret, "
            + "push_mode AS pushMode, push_subscribe_changed AS pushSubscribeChanged";

    @Select("SELECT " + COLS + " FROM api_developer_config WHERE user_id = #{userId}")
    DeveloperConfig findByUser(@Param("userId") String userId);

    @Select("SELECT " + COLS + " FROM api_developer_config WHERE access_key = #{accessKey}")
    DeveloperConfig findByAccessKey(@Param("accessKey") String accessKey);

    @Insert("INSERT INTO api_developer_config (user_id, access_key, app_secret, push_mode, push_subscribe_changed) "
            + "VALUES (#{userId}, #{accessKey}, #{appSecret}, #{pushMode}, FALSE)")
    int insert(DeveloperConfig config);

    @Update("UPDATE api_developer_config SET app_secret = #{appSecret} WHERE user_id = #{userId}")
    int updateSecret(@Param("userId") String userId, @Param("appSecret") String appSecret);

    @Update("UPDATE api_developer_config SET push_mode = #{pushMode} WHERE user_id = #{userId}")
    int updatePushMode(@Param("userId") String userId, @Param("pushMode") String pushMode);
}
