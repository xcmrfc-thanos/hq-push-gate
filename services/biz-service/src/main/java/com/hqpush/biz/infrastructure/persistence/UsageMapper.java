package com.hqpush.biz.infrastructure.persistence;

import org.apache.ibatis.annotations.Insert;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Param;

/**
 * 开放平台接口调用计量 Mapper（对应 {@code open_usage_log} 表）。
 */
@Mapper
public interface UsageMapper {

    @Insert("INSERT INTO open_usage_log (access_key, path, status_code, latency_ms) "
            + "VALUES (#{ak}, #{path}, #{statusCode}, #{latencyMs})")
    int insert(@Param("ak") String ak,
               @Param("path") String path,
               @Param("statusCode") int statusCode,
               @Param("latencyMs") int latencyMs);
}
