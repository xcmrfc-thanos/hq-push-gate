package com.hqpush.biz.domain;

import org.apache.ibatis.annotations.*;

/** 用户 Mapper（"user" 表，PostgreSQL 18）。 */
@Mapper
public interface UserMapper {

    @Select("SELECT id, username, password_hash AS passwordHash, role, status FROM \"user\" WHERE username = #{username}")
    User findByUsername(@Param("username") String username);

    @Select("SELECT id, username, password_hash AS passwordHash, role, status FROM \"user\" WHERE id = #{id}")
    User findById(@Param("id") long id);

    @Insert("INSERT INTO \"user\" (username, password_hash, role) " +
            "VALUES (#{username}, #{passwordHash}, 'USER')")
    @Options(useGeneratedKeys = true, keyProperty = "id", keyColumn = "id")
    int insert(User user);

    @Update("UPDATE \"user\" SET password_hash = #{hash} WHERE id = #{id}")
    int updatePasswordHash(@Param("id") long id, @Param("hash") String hash);

    @Update("UPDATE \"user\" SET email = #{email} WHERE id = #{userId}")
    int updateEmail(@Param("userId") long userId, @Param("email") String email);

    @Update("UPDATE \"user\" SET phone = #{phone} WHERE id = #{userId}")
    int updatePhone(@Param("userId") long userId, @Param("phone") String phone);
}
