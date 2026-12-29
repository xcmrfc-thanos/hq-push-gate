package com.hqpush.biz.infrastructure.persistence;

import com.hqpush.biz.domain.User;
import org.apache.ibatis.annotations.Insert;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Options;
import org.apache.ibatis.annotations.Param;
import org.apache.ibatis.annotations.Select;
import org.apache.ibatis.annotations.Update;

import java.util.List;

/**
 * 用户账号持久化 Mapper（对应 {@code "user"} 表，PostgreSQL 18）。
 */
@Mapper
public interface UserMapper {

    String COLS = "id::text AS id, username, password_hash AS passwordHash, "
            + "email, phone, role, status, created_at AS createdAt";

    @Select("SELECT " + COLS + " FROM \"user\" WHERE username = #{username}")
    User findByUsername(@Param("username") String username);

    @Select("SELECT " + COLS + " FROM \"user\" WHERE id = #{id}")
    User findById(@Param("id") String id);

    @Insert("INSERT INTO \"user\" (username, password_hash, role) "
            + "VALUES (#{username}, #{passwordHash}, 'USER')")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insert(User user);

    @Update("UPDATE \"user\" SET password_hash = #{hash} WHERE id = #{id}")
    int updatePasswordHash(@Param("id") String id, @Param("hash") String hash);

    @Update("UPDATE \"user\" SET email = #{email} WHERE id = #{userId}")
    int updateEmail(@Param("userId") String userId, @Param("email") String email);

    @Update("UPDATE \"user\" SET phone = #{phone} WHERE id = #{userId}")
    int updatePhone(@Param("userId") String userId, @Param("phone") String phone);

    /** 管理端用户分页查询：{@code pattern} 须由调用方转义 LIKE 通配符并包裹 {@code %}。 */
    @Select("<script>"
            + "SELECT id::text AS id, username, email, phone, role, status, created_at AS createdAt "
            + "FROM \"user\" "
            + "<where>"
            + "<if test=\"pattern != null and pattern != ''\">"
            + "AND (username ILIKE #{pattern} ESCAPE '\\' "
            + "OR COALESCE(email, '') ILIKE #{pattern} ESCAPE '\\' "
            + "OR COALESCE(phone, '') ILIKE #{pattern} ESCAPE '\\')"
            + "</if>"
            + "<if test=\"status != null\">AND status = #{status}</if>"
            + "</where>"
            + "ORDER BY created_at DESC, id DESC "
            + "LIMIT #{limit} OFFSET #{offset}"
            + "</script>")
    List<User> listUsers(@Param("pattern") String pattern,
                         @Param("status") Integer status,
                         @Param("limit") int limit,
                         @Param("offset") int offset);

    /** 管理端用户分页总数查询，过滤条件与 {@link #listUsers} 保持一致。 */
    @Select("<script>"
            + "SELECT COUNT(*) FROM \"user\" "
            + "<where>"
            + "<if test=\"pattern != null and pattern != ''\">"
            + "AND (username ILIKE #{pattern} ESCAPE '\\' "
            + "OR COALESCE(email, '') ILIKE #{pattern} ESCAPE '\\' "
            + "OR COALESCE(phone, '') ILIKE #{pattern} ESCAPE '\\')"
            + "</if>"
            + "<if test=\"status != null\">AND status = #{status}</if>"
            + "</where>"
            + "</script>")
    long countUsers(@Param("pattern") String pattern, @Param("status") Integer status);

    @Update("UPDATE \"user\" SET status = #{status} WHERE id = #{id}")
    int updateStatus(@Param("id") String id, @Param("status") int status);
}
