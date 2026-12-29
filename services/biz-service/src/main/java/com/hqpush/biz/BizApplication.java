package com.hqpush.biz;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.scheduling.annotation.EnableScheduling;

/**
 * biz-service 应用入口：提供用户鉴权、预警规则、行情快照、策略雷达与商业化管理 REST 接口。
 */
@SpringBootApplication
@EnableScheduling
public class BizApplication {

    public static void main(String[] args) {
        SpringApplication.run(BizApplication.class, args);
    }
}
