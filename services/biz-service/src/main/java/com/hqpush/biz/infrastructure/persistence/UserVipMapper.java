package com.hqpush.biz.infrastructure.persistence;

import com.hqpush.biz.domain.UserVip;
import org.apache.ibatis.annotations.Insert;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Param;
import org.apache.ibatis.annotations.Select;

import java.util.Date;
import java.util.List;

/**
 * 用户套餐持久化 Mapper（对应 {@code user_vip} 表，{@code allow_sms} 为原生 BOOLEAN）。
 */
@Mapper
public interface UserVipMapper {

    String COLS = "user_id AS userId, plan_type AS planType, expire_time AS expireTime, "
            + "h5_max_sub AS h5MaxSub, api_max_sub AS apiMaxSub, allow_sms AS allowSms, "
            + "channel_default AS channelDefault";

    @Select("SELECT " + COLS + " FROM user_vip WHERE user_id = #{userId}")
    UserVip findByUserId(@Param("userId") String userId);

    /** 事务内行锁查询，供到期降级复核 {@code expire_time} 避免与并发续期冲突。 */
    @Select("SELECT " + COLS + " FROM user_vip WHERE user_id = #{userId} FOR UPDATE")
    UserVip findByUserIdForUpdate(@Param("userId") String userId);

    @Select("SELECT COUNT(*) FROM alert_rule WHERE user_id = #{userId} AND status = 1")
    int countActiveByUser(@Param("userId") String userId);

    /** 套餐发放或降级 UPSERT：保留用户已配置的非空 {@code channel_default}。 */
    @Insert("INSERT INTO user_vip (user_id, plan_type, expire_time, h5_max_sub, api_max_sub, allow_sms, channel_default) "
            + "VALUES (#{userId}, #{planType}, #{expireTime}, #{h5MaxSub}, #{apiMaxSub}, #{allowSms}, "
            + "COALESCE(NULLIF(#{channelDefault,jdbcType=VARCHAR}, ''), 'email')) "
            + "ON CONFLICT (user_id) DO UPDATE SET plan_type = EXCLUDED.plan_type, expire_time = EXCLUDED.expire_time, "
            + "h5_max_sub = EXCLUDED.h5_max_sub, api_max_sub = EXCLUDED.api_max_sub, "
            + "allow_sms = EXCLUDED.allow_sms, "
            + "channel_default = CASE WHEN user_vip.channel_default IS NULL OR btrim(user_vip.channel_default) = '' "
            + "THEN COALESCE(NULLIF(EXCLUDED.channel_default, ''), 'email') ELSE user_vip.channel_default END")
    int upsert(UserVip vip);

    @Select("SELECT user_id FROM user_vip WHERE plan_type != 'free' AND expire_time IS NOT NULL "
            + "AND expire_time < #{now} ORDER BY expire_time LIMIT 200")
    List<String> findExpired(@Param("now") Date now);
}
