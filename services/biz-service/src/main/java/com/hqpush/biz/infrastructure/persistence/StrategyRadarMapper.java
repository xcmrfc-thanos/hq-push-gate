package com.hqpush.biz.infrastructure.persistence;

import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.rulecore.calendar.MarketCalendar;
import org.apache.ibatis.annotations.Delete;
import org.apache.ibatis.annotations.Insert;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Options;
import org.apache.ibatis.annotations.Param;
import org.apache.ibatis.annotations.Select;
import org.apache.ibatis.annotations.Update;

import java.util.List;

/**
 * 策略雷达与触发日志持久化 Mapper（对应 {@code strategy_radar} 与 {@code radar_trigger_log} 表）。
 *
 * <p>到期扫描复用 {@code idx_radar_due} 部分索引与 {@link MarketCalendar#OPEN_MARKET_SQL} 原生 BOOLEAN 过滤。</p>
 */
@Mapper
public interface StrategyRadarMapper {

    String COLS = "id, user_id AS userId, name, market, condition_json::text AS conditionJson, "
            + "filters_json::text AS filtersJson, sort_by AS sortBy, interval_sec AS intervalSec, "
            + "channel_prefer AS channelPrefer, endpoint_ids_json::text AS endpointIdsJson, "
            + "trading_hours_only AS tradingHoursOnly, cooldown_sec AS cooldownSec, status, "
            + "last_run_at AS lastRunAt, next_run_at AS nextRunAt, "
            + "last_hit_count AS lastHitCount, last_hits_json::text AS lastHitsJson, "
            + "created_at AS createdAt, updated_at AS updatedAt";

    String LOG_COLS = "id, radar_id AS radarId, user_id AS userId, event_type AS eventType, "
            + "symbols_json::text AS symbolsJson, hit_count AS hitCount, channel, "
            + "endpoint_id AS endpointId, endpoint_name AS endpointName, delivered, "
            + "status_code AS statusCode, latency_ms AS latencyMs, error_msg AS errorMsg, "
            + "triggered_at AS triggeredAt";

    @Select("SELECT " + COLS + " FROM strategy_radar WHERE user_id = #{userId} ORDER BY id DESC LIMIT 100")
    List<StrategyRadar> listByUser(@Param("userId") String userId);

    @Select("SELECT " + COLS + " FROM strategy_radar WHERE id = #{id}")
    StrategyRadar findById(@Param("id") String id);

    /**
     * 多副本原子认领到期且处于开市窗口的活跃雷达（{@code FOR UPDATE SKIP LOCKED} + 预推 {@code next_run_at}）。
     */
    @Select("UPDATE strategy_radar SET next_run_at = NOW() + make_interval(secs => interval_sec) "
            + "WHERE id IN ("
            + "SELECT id FROM strategy_radar "
            + "WHERE status = 1 AND (next_run_at IS NULL OR next_run_at <= NOW()) "
            + "AND (" + MarketCalendar.OPEN_MARKET_SQL + ") "
            + "ORDER BY next_run_at ASC NULLS FIRST, id ASC "
            + "FOR UPDATE SKIP LOCKED LIMIT #{limit}"
            + ") RETURNING " + COLS)
    @Options(flushCache = Options.FlushCachePolicy.TRUE, useCache = false)
    List<StrategyRadar> claimDueActive(@Param("limit") int limit);

    @Select("SELECT DISTINCT elem->>'symbol' FROM radar_trigger_log l, "
            + "LATERAL jsonb_array_elements(l.symbols_json) AS elem "
            + "WHERE l.radar_id = #{radarId} AND l.event_type = #{eventType} "
            + "AND l.triggered_at > NOW() - make_interval(secs => #{cooldownSec}) "
            + "AND (elem->>'symbol') = ANY(CAST(#{symbolsArray} AS text[]))")
    List<String> recentCoolingSymbols(@Param("radarId") String radarId,
                                      @Param("eventType") String eventType,
                                      @Param("symbolsArray") String symbolsArray,
                                      @Param("cooldownSec") int cooldownSec);

    @Select("SELECT COUNT(*) FROM strategy_radar WHERE user_id = #{userId}")
    int countByUser(@Param("userId") String userId);

    @Select("SELECT id FROM \"user\" WHERE id = #{userId} FOR UPDATE")
    String lockUser(@Param("userId") String userId);

    @Insert("INSERT INTO strategy_radar (user_id, name, market, condition_json, filters_json, sort_by, "
            + "interval_sec, channel_prefer, endpoint_ids_json, trading_hours_only, cooldown_sec, status, next_run_at) "
            + "VALUES (#{userId}, #{name}, #{market}, CAST(#{conditionJson} AS jsonb), CAST(#{filtersJson} AS jsonb), #{sortBy}, "
            + "#{intervalSec}, #{channelPrefer}, CAST(#{endpointIdsJson} AS jsonb), #{tradingHoursOnly}, #{cooldownSec}, 1, NOW())")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insert(StrategyRadar radar);

    @Update("UPDATE strategy_radar SET name = #{name}, market = #{market}, "
            + "condition_json = CAST(#{conditionJson} AS jsonb), filters_json = CAST(#{filtersJson} AS jsonb), "
            + "sort_by = #{sortBy}, interval_sec = #{intervalSec}, channel_prefer = #{channelPrefer}, "
            + "endpoint_ids_json = CAST(#{endpointIdsJson} AS jsonb), trading_hours_only = #{tradingHoursOnly}, "
            + "cooldown_sec = #{cooldownSec}, "
            + "next_run_at = CASE WHEN last_run_at IS NULL THEN NOW() ELSE last_run_at + make_interval(secs => #{intervalSec}) END, "
            + "updated_at = NOW() "
            + "WHERE id = #{id} AND user_id = #{userId}")
    int update(StrategyRadar radar);

    @Update("UPDATE strategy_radar SET status = #{status}, "
            + "next_run_at = CASE WHEN #{status} = 1 THEN NOW() ELSE next_run_at END "
            + "WHERE id = #{id} AND user_id = #{userId}")
    int updateStatus(@Param("id") String id, @Param("userId") String userId, @Param("status") int status);

    @Update("UPDATE strategy_radar SET last_run_at = NOW(), "
            + "next_run_at = NOW() + make_interval(secs => interval_sec), "
            + "last_hit_count = #{hitCount}, last_hits_json = CAST(#{hitsJson} AS jsonb) "
            + "WHERE id = #{id}")
    int updateRunState(@Param("id") String id, @Param("hitCount") int hitCount, @Param("hitsJson") String hitsJson);

    @Update("UPDATE strategy_radar SET last_run_at = NOW(), "
            + "next_run_at = NOW() + make_interval(secs => interval_sec), "
            + "last_hit_count = #{hitCount} WHERE id = #{id}")
    int updateRunStateKeepHits(@Param("id") String id, @Param("hitCount") int hitCount);

    @Delete("DELETE FROM strategy_radar WHERE id = #{id} AND user_id = #{userId}")
    int delete(@Param("id") String id, @Param("userId") String userId);

    @Insert("INSERT INTO radar_trigger_log (radar_id, user_id, event_type, symbols_json, hit_count, "
            + "channel, endpoint_id, endpoint_name, delivered, status_code, latency_ms, error_msg) "
            + "VALUES (#{radarId}, #{userId}, #{eventType}, CAST(#{symbolsJson} AS jsonb), #{hitCount}, "
            + "#{channel}, #{endpointId}, #{endpointName}, #{delivered}, #{statusCode}, #{latencyMs}, #{errorMsg})")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insertLog(RadarTriggerLog log);

    @Select("SELECT " + LOG_COLS + " FROM radar_trigger_log WHERE radar_id = #{radarId} "
            + "ORDER BY id DESC LIMIT #{limit} OFFSET #{offset}")
    List<RadarTriggerLog> listLogs(@Param("radarId") String radarId,
                                   @Param("limit") int limit,
                                   @Param("offset") int offset);

    @Select("SELECT " + LOG_COLS + " FROM radar_trigger_log WHERE id = #{id}")
    RadarTriggerLog findLogById(@Param("id") String id);
}
