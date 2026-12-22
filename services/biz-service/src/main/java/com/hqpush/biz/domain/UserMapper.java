package com.hqpush.biz.domain;

import org.apache.ibatis.annotations.*;

import java.util.List;
import java.util.Map;

/** 用户 Mapper（"user" 表，PostgreSQL 18）。 */
@Mapper
public interface UserMapper {

    @Select("SELECT id, username, password_hash AS passwordHash, role, status FROM \"user\" WHERE username = #{username}")
    User findByUsername(@Param("username") String username);

    @Select("SELECT id, username, password_hash AS passwordHash, role, status FROM \"user\" WHERE id = #{id}")
    User findById(@Param("id") String id);

    @Insert("INSERT INTO \"user\" (username, password_hash, role) " +
            "VALUES (#{username}, #{passwordHash}, 'USER')")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insert(User user);

    @Update("UPDATE \"user\" SET password_hash = #{hash} WHERE id = #{id}")
    int updatePasswordHash(@Param("id") String id, @Param("hash") String hash);

    @Update("UPDATE \"user\" SET email = #{email} WHERE id = #{userId}")
    int updateEmail(@Param("userId") String userId, @Param("email") String email);

    @Update("UPDATE \"user\" SET phone = #{phone} WHERE id = #{userId}")
    int updatePhone(@Param("userId") String userId, @Param("phone") String phone);

    /** 管理端用户分页列表：关键词匹配用户名/邮箱/手机号，status 可空（全部）。 */
    @Select("<script>"
            + "SELECT id::text AS id, username, email, phone, role, status, created_at "
            + "FROM \"user\" "
            + "<where>"
            + "<if test=\"keyword != null and keyword != ''\">"
            + "AND (username ILIKE CONCAT('%', #{keyword}, '%') "
            + "OR COALESCE(email, '') ILIKE CONCAT('%', #{keyword}, '%') "
            + "OR COALESCE(phone, '') ILIKE CONCAT('%', #{keyword}, '%')) "
            + "</if>"
            + "<if test=\"status != null\">AND status = #{status}</if>"
            + "</where>"
            + "ORDER BY created_at DESC, id DESC "
            + "LIMIT #{limit} OFFSET #{offset}"
            + "</script>")
    List<Map<String, Object>> listUsers(@Param("keyword") String keyword,
                                        @Param("status") Integer status,
                                        @Param("limit") int limit,
                                        @Param("offset") int offset);

    /** 管理端启用/禁用账号状态（1=正常，0=禁用）。 */
    @Update("UPDATE \"user\" SET status = #{status} WHERE id = #{id}")
    int updateStatus(@Param("id") String id, @Param("status") int status);
}
