package com.hqpush.biz;

import io.micrometer.prometheusmetrics.PrometheusConfig;
import io.micrometer.prometheusmetrics.PrometheusMeterRegistry;
import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.*;

/** /actuator/prometheus 依赖与导出能力回归（obs #93：缺 micrometer-registry-prometheus 会导致抓取 404/ServiceDown）。 */
class PrometheusEndpointTest {

    @Test
    void prometheusRegistryPresentAndScrapeOutputAvailable() throws Exception {
        PrometheusMeterRegistry registry = new PrometheusMeterRegistry(PrometheusConfig.DEFAULT);
        registry.counter("hq_biz_test_counter").increment(2);
        String scrape = registry.scrape();
        assertTrue(scrape.contains("hq_biz_test_counter"), scrape);
        // Spring Boot actuator Prometheus 自动配置/端点类必须可加载（由 registry 依赖触发）
        assertNotNull(Class.forName(
                "org.springframework.boot.micrometer.metrics.autoconfigure.export.prometheus.PrometheusMetricsExportAutoConfiguration"));
        assertNotNull(Class.forName(
                "org.springframework.boot.micrometer.metrics.autoconfigure.export.prometheus.PrometheusScrapeEndpoint"));
        registry.close();
    }

}
