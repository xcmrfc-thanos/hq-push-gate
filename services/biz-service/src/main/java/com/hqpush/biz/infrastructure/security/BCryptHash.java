package com.hqpush.biz.infrastructure.security;

import org.springframework.security.crypto.bcrypt.BCryptPasswordEncoder;

/**
 * 口令哈希工具（纯 BCrypt cost=12，无旧算法回退）。
 *
 * <p>提供恒定耗时占位哈希 {@link #DUMMY_HASH}，供未知账号登录路径执行等时比对以防用户名枚举侧信道。</p>
 */
public final class BCryptHash {

    /** 有效 cost=12 BCrypt 占位哈希，用于未知用户的恒定时间口令校验。 */
    public static final String DUMMY_HASH =
            "$2a$12$R9h/cIPz0gi.URNNX3kh2OPST9/PgBkqquzi.Ss7KIUgO2t0jWMUW";

    private static final BCryptPasswordEncoder ENCODER = new BCryptPasswordEncoder(12);

    private BCryptHash() {
    }

    /** 生成 BCrypt 哈希（每次内置独立随机盐）。 */
    public static String of(String password) {
        return ENCODER.encode(password);
    }

    /** 校验口令与 BCrypt 哈希是否匹配；非 BCrypt 格式一律返回 {@code false}。 */
    public static boolean verify(String password, String hash) {
        if (password == null || hash == null || !hash.startsWith("$2")) {
            return false;
        }
        return ENCODER.matches(password, hash);
    }
}
