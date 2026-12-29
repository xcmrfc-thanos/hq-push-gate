package com.hqpush.biz.infrastructure.persistence;

import org.apache.ibatis.annotations.Insert;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Param;

/**
 * 管理操作审计持久化 Mapper（对应 {@code admin_audit_log} 表）。
 */
@Mapper
public interface AuditMapper {

    @Insert("INSERT INTO admin_audit_log (operator, action, target_type, target_id, detail) "
            + "VALUES (#{operator}, #{action}, #{targetType}, #{targetId}, #{detail})")
    int insert(@Param("operator") String operator,
               @Param("action") String action,
               @Param("targetType") String targetType,
               @Param("targetId") String targetId,
               @Param("detail") String detail);
}
