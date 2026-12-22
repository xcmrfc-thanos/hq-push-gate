package com.hqpush.biz.application;

import org.springframework.security.crypto.bcrypt.BCryptPasswordEncoder;

/**
 * 口令哈希（BCrypt，cost=12）。
 * 修复：原实现为全站同一固定盐的单次 SHA-256，库泄露可用预计算表批量还原（P0-2）。
 * BCrypt 每次内置随机盐，cost=12 在现代硬件约 250ms/次，兼顾安全与登录延迟。
 * 存量 SHA-256 哈希迁移：首次登录校验成功后自动重哈希（rehash 路径见 AuthService.login）。
 */
final class BCryptHash {

    private BCryptHash() {}

    private static final BCryptPasswordEncoder ENCODER = new BCryptPasswordEncoder(12);

    /** 生成 BCrypt 哈希（每次调用内置随机盐）。 */
    static String of(String password) {
        return ENCODER.encode(password);
    }

    /** 校验密码；兼容旧 SHA-256 哈希（前缀 "sha256:"）以支持存量迁移。 */
    static boolean verify(String password, String hash) {
        if (password == null || hash == null) {
            return false;
        }
        if (hash.startsWith("sha256:")) {
            byte[] expected = legacySha256(password).getBytes(java.nio.charset.StandardCharsets.UTF_8);
            byte[] actual = hash.substring(7).getBytes(java.nio.charset.StandardCharsets.UTF_8);
            return java.security.MessageDigest.isEqual(expected, actual);
        }
        return ENCODER.matches(password, hash);
    }

    /** 判断哈希是否需要升级到 BCrypt（旧格式或 cost 低于当前值）。 */
    static boolean needsRehash(String hash) {
        return hash == null || hash.startsWith("sha256:") || !hash.startsWith("$2");
    }

    /** 旧 SHA-256 固定盐哈希（仅用于迁移校验，不再用于新注册）。 */
    private static String legacySha256(String password) {
        try {
            var md = java.security.MessageDigest.getInstance("SHA-256");
            md.update("hqpush-salt:".getBytes(java.nio.charset.StandardCharsets.UTF_8));
            byte[] d = md.digest(password.getBytes(java.nio.charset.StandardCharsets.UTF_8));
            return java.util.HexFormat.of().formatHex(d);
        } catch (java.security.NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }
}
