package com.hqpush.biz.interfaces.controller;

import org.junit.jupiter.api.Test;
import org.springframework.data.redis.connection.RedisConnection;
import org.springframework.data.redis.connection.RedisConnectionFactory;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;

import javax.sql.DataSource;
import java.sql.Connection;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/** HealthController 单测：/healthz 200 与 /readyz DB+Redis 联合检查 200/503。 */
class HealthControllerTest {

    @Test
    void healthzAlwaysReturns200AndReadyzChecksDbAndRedis() throws Exception {
        DataSource ds = mock(DataSource.class);
        Connection conn = mock(Connection.class);
        when(ds.getConnection()).thenReturn(conn);
        when(conn.isValid(2)).thenReturn(true);

        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        RedisConnectionFactory factory = mock(RedisConnectionFactory.class);
        RedisConnection redisConn = mock(RedisConnection.class);
        when(redis.getConnectionFactory()).thenReturn(factory);
        when(factory.getConnection()).thenReturn(redisConn);
        when(redisConn.ping()).thenReturn("PONG");

        HealthController c = new HealthController(ds, redis);
        try {
            ResponseEntity<Map<String, Object>> hz = c.healthz();
            assertEquals(HttpStatus.OK, hz.getStatusCode());
            assertEquals("ok", hz.getBody().get("status"));

            ResponseEntity<Map<String, Object>> rz = c.readyz();
            assertEquals(HttpStatus.OK, rz.getStatusCode());
            assertEquals("ok", rz.getBody().get("status"));
        } finally {
            c.shutdown();
        }
    }

    @Test
    void readyzReturns503WhenDbOrRedisFails() throws Exception {
        DataSource ds = mock(DataSource.class);
        when(ds.getConnection()).thenThrow(new RuntimeException("pg down"));

        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        RedisConnectionFactory factory = mock(RedisConnectionFactory.class);
        RedisConnection redisConn = mock(RedisConnection.class);
        when(redis.getConnectionFactory()).thenReturn(factory);
        when(factory.getConnection()).thenReturn(redisConn);
        when(redisConn.ping()).thenReturn("PONG");

        HealthController c = new HealthController(ds, redis);
        try {
            ResponseEntity<Map<String, Object>> rz = c.readyz();
            assertEquals(HttpStatus.SERVICE_UNAVAILABLE, rz.getStatusCode());
            assertEquals("not_ready", rz.getBody().get("status"));
            @SuppressWarnings("unchecked")
            Map<String, String> checks = (Map<String, String>) rz.getBody().get("checks");
            assertEquals("fail", checks.get("postgres"));
            assertEquals("ok", checks.get("redis"));
        } finally {
            c.shutdown();
        }
    }
}
