package com.hqpush.biz.config;

import com.fasterxml.jackson.databind.ObjectMapper;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.context.annotation.Primary;

/**
 * 统一 Jackson 2 {@link ObjectMapper} Bean 配置：全局单一实例注入，消除业务层散落构造。
 */
@Configuration
public class Jackson2Config {

    private static final ObjectMapper SHARED = new ObjectMapper();

    @Bean
    @Primary
    public ObjectMapper objectMapper() {
        return SHARED;
    }

    /** 供 Logback 编码器等非 Spring 容器组件复用同一实例。 */
    public static ObjectMapper sharedObjectMapper() {
        return SHARED;
    }
}
