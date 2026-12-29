package com.hqpush.biz.infrastructure.client;

import org.springframework.http.client.JdkClientHttpRequestFactory;

import java.net.http.HttpClient;
import java.time.Duration;
import java.util.Objects;

/**
 * 基于 JDK 21 原生 {@link HttpClient} 的出站 HTTP 工厂。
 *
 * <p>默认启用 HTTP/2（自动协商降级 HTTP/1.1）、连接复用池、禁用出站自动重定向，
 * 并显式配置连接与读取超时；支持全局复用单个共享 {@link HttpClient} Bean 以减少 selector 线程与连接池开销。</p>
 */
public final class OutboundHttpClients {

    private OutboundHttpClients() {
    }

    /** 构造配置连接超时、HTTP/2 与禁重定向的 JDK 21 {@link HttpClient}。 */
    public static HttpClient newHttpClient(Duration connectTimeout) {
        validatePositive(connectTimeout, "connectTimeout");
        return HttpClient.newBuilder()
                .version(HttpClient.Version.HTTP_2)
                .followRedirects(HttpClient.Redirect.NEVER)
                .connectTimeout(connectTimeout)
                .build();
    }

    /** 复用共享 {@link HttpClient} 构造带显式读取超时的 {@link JdkClientHttpRequestFactory}。 */
    public static JdkClientHttpRequestFactory requestFactory(HttpClient sharedClient, Duration readTimeout) {
        Objects.requireNonNull(sharedClient, "sharedClient");
        validatePositive(readTimeout, "readTimeout");
        JdkClientHttpRequestFactory factory = new JdkClientHttpRequestFactory(sharedClient);
        factory.setReadTimeout(readTimeout);
        return factory;
    }

    /** 构造带显式连接超时与读取超时的 {@link JdkClientHttpRequestFactory}（供独立单测使用）。 */
    public static JdkClientHttpRequestFactory requestFactory(Duration connectTimeout, Duration readTimeout) {
        return requestFactory(newHttpClient(connectTimeout), readTimeout);
    }

    private static void validatePositive(Duration duration, String name) {
        Objects.requireNonNull(duration, name);
        if (duration.isZero() || duration.isNegative()) {
            throw new IllegalArgumentException(name + " must be positive");
        }
    }
}
