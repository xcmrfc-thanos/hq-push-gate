package com.hqpush.biz.infrastructure.persistence;

import org.apache.ibatis.annotations.Insert;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Param;

import java.util.List;

/**
 * 开放平台接口调用计量 Mapper（对应 {@code open_usage_log} 表）。
 */
@Mapper
public interface UsageMapper {

    record UsageEntry(String ak, String path, int statusCode, int latencyMs) {
    }

    @Insert("INSERT INTO open_usage_log (access_key, path, status_code, latency_ms) "
            + "VALUES (#{ak}, #{path}, #{statusCode}, #{latencyMs})")
    int insert(@Param("ak") String ak,
               @Param("path") String path,
               @Param("statusCode") int statusCode,
               @Param("latencyMs") int latencyMs);

    @Insert("<script>INSERT INTO open_usage_log (access_key, path, status_code, latency_ms) VALUES "
            + "<foreach collection='entries' item='e' separator=','>"
            + "(#{e.ak}, #{e.path}, #{e.statusCode}, #{e.latencyMs})"
            + "</foreach></script>")
    int insertBatch(@Param("entries") List<UsageEntry> entries);
}
