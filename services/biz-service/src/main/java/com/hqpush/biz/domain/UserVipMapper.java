package com.hqpush.biz.domain;

import org.apache.ibatis.annotations.*;

/** 用户套餐 Mapper（docs/10 §8；无记录按 free 默认值，service 层兜底）。B19 补写路径。 */
@Mapper
public interface UserVipMapper {

    @Select("SELECT user_id AS userId, plan_type AS planType, expire_time AS expireTime, " +
            "h5_max_sub AS h5MaxSub, api_max_sub AS apiMaxSub, allow_sms AS allowSms, " +
            "channel_default AS channelDefault FROM user_vip WHERE user_id = #{userId}")
    UserVip findByUserId(@Param("userId") String userId);

    @Select("SELECT COUNT(*) FROM alert_rule WHERE user_id = #{userId} AND status = 1")
    int countActiveByUser(@Param("userId") String userId);

    /** 套餐发放/降级 UPSERT：保留用户已配置的非空 channel_default（仅空值回落 email）。 */
    @Insert("INSERT INTO user_vip (user_id, plan_type, expire_time, h5_max_sub, api_max_sub, allow_sms, channel_default) " +
            "VALUES (#{userId}, #{planType}, #{expireTime}, #{h5MaxSub}, #{apiMaxSub}, #{allowSms}, " +
            "COALESCE(NULLIF(#{channelDefault,jdbcType=VARCHAR}, ''), 'email')) " +
            "ON CONFLICT (user_id) DO UPDATE SET plan_type = EXCLUDED.plan_type, expire_time = EXCLUDED.expire_time, " +
            "h5_max_sub = EXCLUDED.h5_max_sub, api_max_sub = EXCLUDED.api_max_sub, " +
            "allow_sms = EXCLUDED.allow_sms, " +
            "channel_default = CASE WHEN user_vip.channel_default IS NULL OR btrim(user_vip.channel_default) = '' " +
            "THEN COALESCE(NULLIF(EXCLUDED.channel_default, ''), 'email') ELSE user_vip.channel_default END")
    int upsert(UserVip v);

    /** 自助绑定 Webhook/默认渠道 UPSERT：免费用户尚无 user_vip 行时也真实落盘；
     *  入参 null 表示保留原字段，非 null（含空串清空）覆盖。 */
    @Insert("INSERT INTO user_vip (user_id, plan_type, expire_time, h5_max_sub, api_max_sub, allow_sms, " +
            "channel_default, dingtalk_webhook, feishu_webhook) " +
            "VALUES (#{userId}, 'free', NULL, 5, 20, false, COALESCE(#{channelDefault,jdbcType=VARCHAR}, 'email'), " +
            "#{dingtalk,jdbcType=VARCHAR}, #{feishu,jdbcType=VARCHAR}) " +
            "ON CONFLICT (user_id) DO UPDATE SET " +
            "dingtalk_webhook = COALESCE(CAST(#{dingtalk,jdbcType=VARCHAR} AS text), user_vip.dingtalk_webhook), " +
            "feishu_webhook = COALESCE(CAST(#{feishu,jdbcType=VARCHAR} AS text), user_vip.feishu_webhook), " +
            "channel_default = COALESCE(CAST(#{channelDefault,jdbcType=VARCHAR} AS text), user_vip.channel_default)")
    int updateWebhooks(@Param("userId") String userId, @Param("dingtalk") String dingtalk,
                       @Param("feishu") String feishu, @Param("channelDefault") String channelDefault);

    /** 过期未降级套餐（expire_time 已过且非 free，单批上限 200）——到期降级 Job 用（docs/12 B19 收尾）。 */
    @Select("SELECT user_id FROM user_vip WHERE plan_type != 'free' AND expire_time IS NOT NULL " +
            "AND expire_time < #{now} ORDER BY expire_time LIMIT 200")
    java.util.List<String> findExpired(@Param("now") java.util.Date now);
}
