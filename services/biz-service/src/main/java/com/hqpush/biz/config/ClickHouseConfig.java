package com.hqpush.biz.config;

import org.springframework.beans.factory.annotation.Value;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.http.client.SimpleClientHttpRequestFactory;
import org.springframework.web.client.RestClient;

/**
 * ClickHouse 只读客户端与 hq-gateway 内部控制客户端装配配置。
 */
@Configuration
public class ClickHouseConfig {

    @Bean
    public RestClient ckRestClient(
            @Value("${hq.clickhouse.url}") String baseUrl,
            @Value("${hq.clickhouse.user}") String user,
            @Value("${hq.clickhouse.password}") String password) {
        SimpleClientHttpRequestFactory rf = new SimpleClientHttpRequestFactory();
        rf.setConnectTimeout(3_000);
        rf.setReadTimeout(8_000);
        return RestClient.builder()
                .requestFactory(rf)
                .baseUrl(baseUrl)
                .defaultHeaders(h -> h.setBasicAuth(user, password))
                .build();
    }

    @Bean
    public RestClient gatewayRestClient(@Value("${hq.gateway.url}") String baseUrl) {
        SimpleClientHttpRequestFactory rf = new SimpleClientHttpRequestFactory();
        rf.setConnectTimeout(3_000);
        rf.setReadTimeout(8_000);
        return RestClient.builder().requestFactory(rf).baseUrl(baseUrl).build();
    }
}
