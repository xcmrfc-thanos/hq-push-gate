package com.hqpush.biz.config;

import com.hqpush.biz.infrastructure.client.OutboundHttpClients;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.http.client.JdkClientHttpRequestFactory;
import org.springframework.web.client.RestClient;

import java.net.http.HttpClient;
import java.time.Duration;

/**
 * 全局共享出站 {@link HttpClient} Bean 以及 ClickHouse / hq-gateway 客户端装配配置。
 */
@Configuration
public class ClickHouseConfig {

    private static final Duration CONNECT_TIMEOUT = Duration.ofSeconds(3);
    private static final Duration READ_TIMEOUT = Duration.ofSeconds(8);

    /** 全应用唯一的 JDK 21 {@link HttpClient} Bean（ClickHouse/Gateway/AI/Notify/Turnstile 共享）。 */
    @Bean
    public HttpClient sharedHttpClient() {
        return OutboundHttpClients.newHttpClient(CONNECT_TIMEOUT);
    }

    @Bean
    public RestClient ckRestClient(
            HttpClient sharedHttpClient,
            @Value("${hq.clickhouse.url}") String baseUrl,
            @Value("${hq.clickhouse.user}") String user,
            @Value("${hq.clickhouse.password}") String password) {
        return buildClickHouseClient(sharedHttpClient, baseUrl, user, password, READ_TIMEOUT);
    }

    @Bean
    public RestClient gatewayRestClient(
            HttpClient sharedHttpClient,
            @Value("${hq.gateway.url}") String baseUrl) {
        return buildGatewayClient(sharedHttpClient, baseUrl, READ_TIMEOUT);
    }

    static RestClient buildClickHouseClient(HttpClient httpClient, String baseUrl,
                                            String user, String password, Duration readTimeout) {
        JdkClientHttpRequestFactory rf = OutboundHttpClients.requestFactory(httpClient, readTimeout);
        return RestClient.builder()
                .requestFactory(rf)
                .baseUrl(baseUrl)
                .defaultHeaders(h -> h.setBasicAuth(user, password))
                .build();
    }

    static RestClient buildGatewayClient(HttpClient httpClient, String baseUrl, Duration readTimeout) {
        JdkClientHttpRequestFactory rf = OutboundHttpClients.requestFactory(httpClient, readTimeout);
        return RestClient.builder().requestFactory(rf).baseUrl(baseUrl).build();
    }
}
