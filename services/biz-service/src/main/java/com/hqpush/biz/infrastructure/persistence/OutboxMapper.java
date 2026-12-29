package com.hqpush.biz.infrastructure.persistence;

import com.hqpush.biz.domain.OutboxEvent;
import org.apache.ibatis.annotations.Insert;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Options;
import org.apache.ibatis.annotations.Param;
import org.apache.ibatis.annotations.Update;

/**
 * 事务发件箱 Mapper（对应 {@code outbox_event} 表）。
 */
@Mapper
public interface OutboxMapper {

    @Insert("INSERT INTO outbox_event (aggregate_type, aggregate_id, event_type, event_key, payload, "
            + "status, retry_count, next_retry_at) "
            + "VALUES (#{aggregateType}, #{aggregateId}, #{eventType}, #{eventKey}, CAST(#{payload} AS jsonb), "
            + "'PENDING', 0, NOW()) "
            + "ON CONFLICT (event_key) DO NOTHING")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insert(OutboxEvent event);

    @Update("UPDATE outbox_event SET status = 'PUBLISHED', published_at = NOW() "
            + "WHERE event_key = #{eventKey} AND event_type = #{eventType} AND status = 'PENDING'")
    int markPublished(@Param("eventKey") String eventKey, @Param("eventType") String eventType);
}
