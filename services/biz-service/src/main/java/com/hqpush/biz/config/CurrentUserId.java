package com.hqpush.biz.config;

import java.lang.annotation.ElementType;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;

/** 标记 Controller 的 String 参数为当前登录用户 ID（由 {@link CurrentUserIdArgumentResolver} 从 Bearer JWT 解析）。 */
@Target(ElementType.PARAMETER)
@Retention(RetentionPolicy.RUNTIME)
public @interface CurrentUserId {
}
