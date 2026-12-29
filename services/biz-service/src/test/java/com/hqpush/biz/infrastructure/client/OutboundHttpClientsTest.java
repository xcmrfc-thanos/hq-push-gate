package com.hqpush.biz.infrastructure.client;

import com.hqpush.biz.application.exception.DependencyUnavailableException;
import com.hqpush.biz.config.ClickHouseConfig;
import com.hqpush.biz.infrastructure.security.InternalTokenService;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.springframework.http.client.JdkClientHttpRequestFactory;
import org.springframework.web.client.ResourceAccessException;
import org.springframework.web.client.RestClient;

import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.http.HttpClient;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicReference;
import java.util.function.Consumer;

import static org.junit.jupiter.api.Assertions.*;

/**
 * JDK 21 原生 {@link HttpClient} + {@link JdkClientHttpRequestFactory} 超时与真实线程中断取消单测。
 *
 * <p>全部使用本地回环 {@link HttpServer}（零外部网络），验证读超时快速失败、
 * {@link Future#cancel(boolean)} 真实中断慢调用后单线程 {@code radarPool} 立即恢复不饿死，
 * 以及 {@link ClickHouseConfig} 装配的 {@link RestClient} 连通性。</p>
 */
class OutboundHttpClientsTest {

    private HttpServer server;
    private ExecutorService serverExec;
    private CountDownLatch releaseSlowHandler;

    @AfterEach
    void tearDown() {
        if (releaseSlowHandler != null) {
            releaseSlowHandler.countDown();
        }
        if (server != null) {
            server.stop(0);
        }
        if (serverExec != null) {
            serverExec.shutdownNow();
        }
    }

    @Test
    void buildsHttp2NoRedirectClientWithExplicitTimeouts() {
        HttpClient client = OutboundHttpClients.newHttpClient(Duration.ofSeconds(3));
        assertEquals(HttpClient.Version.HTTP_2, client.version());
        assertEquals(HttpClient.Redirect.NEVER, client.followRedirects());
        assertEquals(Duration.ofSeconds(3), client.connectTimeout().orElseThrow());

        JdkClientHttpRequestFactory rf = OutboundHttpClients.requestFactory(
                Duration.ofSeconds(2), Duration.ofSeconds(5));
        assertNotNull(rf);

        assertThrows(IllegalArgumentException.class,
                () -> OutboundHttpClients.requestFactory(Duration.ZERO, Duration.ofSeconds(1)));
        assertThrows(IllegalArgumentException.class,
                () -> OutboundHttpClients.requestFactory(Duration.ofSeconds(1), Duration.ofMillis(-1)));
    }

    @Test
    void aiScreenerClientEnforcesReadTimeoutPromptly() throws Exception {
        releaseSlowHandler = new CountDownLatch(1);
        startLocalServer(srv -> srv.createContext("/api/v1/ai/screen", ex -> {
            ex.getRequestBody().readAllBytes();
            awaitQuietly(releaseSlowHandler, 10);
        }));

        AiScreenerClient client = new AiScreenerClient(baseUrl(), Duration.ofSeconds(2), Duration.ofMillis(200));
        long startNs = System.nanoTime();
        assertThrows(ResourceAccessException.class, () ->
                client.screen("A_SHARE", Map.of("type", "MA_BULL"), Map.of(), "pct_desc", 10));
        long elapsedMs = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - startNs);
        assertTrue(elapsedMs < 3_000, "read timeout should abort promptly, elapsed=" + elapsedMs + "ms");
    }

    @Test
    void aiScreenerClientHonorsFutureCancelInterruptionWithoutStarvingRadarPool() throws Exception {
        CountDownLatch slowInFlight = new CountDownLatch(1);
        releaseSlowHandler = new CountDownLatch(1);
        startLocalServer(srv -> srv.createContext("/api/v1/ai/screen", ex -> {
            String reqText = new String(ex.getRequestBody().readAllBytes(), StandardCharsets.UTF_8);
            if (reqText.contains("SLOW_PROBE")) {
                slowInFlight.countDown();
                awaitQuietly(releaseSlowHandler, 15);
                return;
            }
            byte[] resp = "{\"code\":0,\"data\":{\"symbols\":[{\"symbol\":\"600519\"}]}}"
                    .getBytes(StandardCharsets.UTF_8);
            ex.getResponseHeaders().set("Content-Type", "application/json");
            ex.sendResponseHeaders(200, resp.length);
            try (OutputStream os = ex.getResponseBody()) {
                os.write(resp);
            }
        }));

        // 读超时设为 15s，确保终止完全来自 Future.cancel(true) 线程中断而非读超时
        AiScreenerClient client = new AiScreenerClient(baseUrl(), Duration.ofSeconds(2), Duration.ofSeconds(15));
        ExecutorService singleThreadRadarPool = Executors.newSingleThreadExecutor(r -> {
            Thread t = new Thread(r, "test-radar-pool");
            t.setDaemon(true);
            return t;
        });
        try {
            CountDownLatch workerExited = new CountDownLatch(1);
            AtomicReference<Throwable> workerError = new AtomicReference<>();
            AtomicBoolean interruptPreserved = new AtomicBoolean(false);

            Future<?> slowFuture = singleThreadRadarPool.submit(() -> {
                try {
                    client.screen("A_SHARE", Map.of("type", "SLOW_PROBE"), Map.of(), "pct_desc", 10);
                } catch (Throwable t) {
                    workerError.set(t);
                    interruptPreserved.set(Thread.currentThread().isInterrupted());
                } finally {
                    workerExited.countDown();
                }
            });

            assertTrue(slowInFlight.await(3, TimeUnit.SECONDS), "slow request must reach local server");

            long cancelStartNs = System.nanoTime();
            assertTrue(slowFuture.cancel(true));
            assertTrue(workerExited.await(2, TimeUnit.SECONDS),
                    "in-flight JDK HttpClient request must abort immediately on Future.cancel(true)");
            long cancelMs = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - cancelStartNs);
            assertTrue(cancelMs < 2_000, "interrupted call must return well before 15s read timeout: " + cancelMs + "ms");
            assertInstanceOf(ResourceAccessException.class, workerError.get());
            assertTrue(interruptPreserved.get(), "interrupt status should be preserved on cancellation");

            // 单线程池释放后必须能立刻完成下一条正常选股请求，证明 radarPool 不会被慢请求饿死
            Future<List<Map<String, Object>>> fastFuture = singleThreadRadarPool.submit(() ->
                    client.screen("A_SHARE", Map.of("type", "FAST_PROBE"), Map.of(), "pct_desc", 10));
            List<Map<String, Object>> fastResult = fastFuture.get(3, TimeUnit.SECONDS);
            assertEquals(1, fastResult.size());
            assertEquals("600519", fastResult.get(0).get("symbol"));
        } finally {
            singleThreadRadarPool.shutdownNow();
        }
    }

    @Test
    void alertProxyAndClickHouseConfigClientsWorkAndEnforceTimeouts() throws Exception {
        releaseSlowHandler = new CountDownLatch(1);
        AtomicReference<String> seenAuth = new AtomicReference<>();
        startLocalServer(srv -> {
            srv.createContext("/internal/v1/hooks/radar", ex -> {
                ex.getRequestBody().readAllBytes();
                awaitQuietly(releaseSlowHandler, 10);
            });
            srv.createContext("/ok", ex -> {
                seenAuth.set(ex.getRequestHeaders().getFirst("Authorization"));
                byte[] resp = "{\"status\":\"ok\"}".getBytes(StandardCharsets.UTF_8);
                ex.getResponseHeaders().set("Content-Type", "application/json");
                ex.sendResponseHeaders(200, resp.length);
                try (OutputStream os = ex.getResponseBody()) {
                    os.write(resp);
                }
            });
        });

        AlertProxyService proxy = new AlertProxyService(
                baseUrl(),
                new InternalTokenService("cur-tok", "", "dev"),
                Duration.ofSeconds(2),
                Duration.ofMillis(200));
        long startNs = System.nanoTime();
        assertThrows(DependencyUnavailableException.class, () -> proxy.pushRadarHook(Map.of("radar_id", "r1")));
        long elapsedMs = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - startNs);
        assertTrue(elapsedMs < 3_000, "notify proxy read timeout should abort promptly, elapsed=" + elapsedMs + "ms");

        ClickHouseConfig cfg = new ClickHouseConfig();
        HttpClient shared = cfg.sharedHttpClient();
        RestClient ck = cfg.ckRestClient(shared, baseUrl(), "hqpush", "secret");
        assertEquals("{\"status\":\"ok\"}", ck.get().uri("/ok").retrieve().body(String.class));
        assertNotNull(seenAuth.get());
        assertTrue(seenAuth.get().startsWith("Basic "));

        RestClient gw = cfg.gatewayRestClient(shared, baseUrl());
        assertEquals("{\"status\":\"ok\"}", gw.get().uri("/ok").retrieve().body(String.class));
    }

    private void startLocalServer(Consumer<HttpServer> routes) throws Exception {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        serverExec = Executors.newCachedThreadPool();
        server.setExecutor(serverExec);
        routes.accept(server);
        server.start();
    }

    private String baseUrl() {
        return "http://127.0.0.1:" + server.getAddress().getPort();
    }

    private static void awaitQuietly(CountDownLatch latch, long seconds) {
        try {
            latch.await(seconds, TimeUnit.SECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }
}
