package com.hqpush.biz.config;

import com.hqpush.biz.infrastructure.client.OutboundHttpClients;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.http.client.JdkClientHttpRequestFactory;
import org.springframework.web.client.RestClient;

import java.time.Duration;

/**
 * ClickHouse 只读客户端与 hq-gateway 内部控制客户端装配配置（JDK 21 原生 {@code HttpClient}）。
 */
@Configuration
public class ClickHouseConfig {

    private static final Duration CONNECT_TIMEOUT = Duration.ofSeconds(3);
    private static final Duration READ_TIMEOUT = Duration.ofSeconds(8);

    @Bean
    public RestClient ckRestClient(
            @Value("${hq.clickhouse.url}") String baseUrl,
            @Value("${hq.clickhouse.user}") String user,
            @Value("${hq.clickhouse.password}") String password) {
        return buildClickHouseClient(baseUrl, user, password, CONNECT_TIMEOUT, READ_TIMEOUT);
    }

    @Bean
    public RestClient gatewayRestClient(@Value("${hq.gateway.url}") String baseUrl) {
        return buildGatewayClient(baseUrl, CONNECT_TIMEOUT, READ_TIMEOUT);
    }

    static RestClient buildClickHouseClient(String baseUrl, String user, String password,
                                            Duration connectTimeout, Duration readTimeout) {
        JdkClientHttpRequestFactory rf = OutboundHttpClients.requestFactory(connectTimeout, readTimeout);
        return RestClient.builder()
                .requestFactory(rf)
                .baseUrl(baseUrl)
                .defaultHeaders(h -> h.setBasicAuth(user, password))
                .build();
    }

    static RestClient buildGatewayClient(String baseUrl, Duration connectTimeout, Duration readTimeout) {
        JdkClientHttpRequestFactory rf = OutboundHttpClients.requestFactory(connectTimeout, readTimeout);
        return RestClient.builder().requestFactory(rf).baseUrl(baseUrl).build();
    }
}
