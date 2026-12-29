package com.hqpush.biz.interfaces.controller;

import jakarta.annotation.PreDestroy;
import org.springframework.data.redis.connection.RedisConnection;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

import javax.sql.DataSource;
import java.sql.Connection;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;

/**
 * 存活与就绪探针控制器（{@code GET /healthz} 与 {@code GET /readyz}）。
 *
 * <p>{@code /readyz} 在 2 秒有界超时内并行检查 PostgreSQL 与 Redis 连通性，任一依赖异常或超时返回 HTTP 503。</p>
 */
@RestController
public class HealthController {

    private static final long PROBE_TIMEOUT_MS = 2_000L;

    private final DataSource dataSource;
    private final StringRedisTemplate redis;
    private final ExecutorService probeExecutor = Executors.newFixedThreadPool(2, r -> {
        Thread t = new Thread(r, "readyz-probe");
        t.setDaemon(true);
        return t;
    });

    public HealthController(DataSource dataSource, StringRedisTemplate redis) {
        this.dataSource = dataSource;
        this.redis = redis;
    }

    @GetMapping("/healthz")
    public ResponseEntity<Map<String, Object>> healthz() {
        return ResponseEntity.ok(Map.of("status", "ok"));
    }

    @GetMapping("/readyz")
    public ResponseEntity<Map<String, Object>> readyz() {
        CompletableFuture<Boolean> dbFuture = CompletableFuture.supplyAsync(this::checkPostgres, probeExecutor);
        CompletableFuture<Boolean> redisFuture = CompletableFuture.supplyAsync(this::checkRedis, probeExecutor);

        long deadlineNs = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(PROBE_TIMEOUT_MS);
        boolean dbOk = awaitBoolean(dbFuture, deadlineNs);
        boolean redisOk = awaitBoolean(redisFuture, deadlineNs);

        Map<String, String> checks = new LinkedHashMap<>();
        checks.put("postgres", dbOk ? "ok" : "fail");
        checks.put("redis", redisOk ? "ok" : "fail");

        Map<String, Object> body = new LinkedHashMap<>();
        body.put("status", (dbOk && redisOk) ? "ok" : "not_ready");
        body.put("checks", checks);
        return ResponseEntity.status((dbOk && redisOk) ? HttpStatus.OK : HttpStatus.SERVICE_UNAVAILABLE)
                .body(body);
    }

    private boolean checkPostgres() {
        if (dataSource == null) {
            return false;
        }
        try (Connection conn = dataSource.getConnection()) {
            return conn != null && conn.isValid(2);
        } catch (Exception e) {
            return false;
        }
    }

    private boolean checkRedis() {
        if (redis == null || redis.getConnectionFactory() == null) {
            return false;
        }
        try (RedisConnection conn = redis.getConnectionFactory().getConnection()) {
            String pong = conn.ping();
            return pong != null && !pong.isBlank();
        } catch (Exception e) {
            return false;
        }
    }

    private static boolean awaitBoolean(CompletableFuture<Boolean> future, long deadlineNs) {
        long remainingMs = Math.max(1L, TimeUnit.NANOSECONDS.toMillis(deadlineNs - System.nanoTime()));
        try {
            return Boolean.TRUE.equals(future.get(remainingMs, TimeUnit.MILLISECONDS));
        } catch (Exception e) {
            future.cancel(true);
            return false;
        }
    }

    @PreDestroy
    public void shutdown() {
        probeExecutor.shutdownNow();
    }
}
