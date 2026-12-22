package com.hqpush.biz.config;

import com.fasterxml.jackson.databind.ObjectMapper;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.context.annotation.Primary;

/** 统一 Jackson 2 ObjectMapper Bean：供业务层/控制器复用，消除散落的 new ObjectMapper()。 */
@Configuration
public class Jackson2Config {

    @Bean
    @Primary
    public ObjectMapper objectMapper() {
        return new ObjectMapper();
    }
}
