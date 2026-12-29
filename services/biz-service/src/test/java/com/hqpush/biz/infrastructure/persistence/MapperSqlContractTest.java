package com.hqpush.biz.infrastructure.persistence;

import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.DeveloperConfig;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.rulecore.calendar.MarketCalendar;
import org.apache.ibatis.annotations.Delete;
import org.apache.ibatis.annotations.Insert;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Options;
import org.apache.ibatis.annotations.Select;
import org.apache.ibatis.annotations.Update;
import org.junit.jupiter.api.Test;

import java.lang.reflect.Method;
import java.util.Date;

import static org.junit.jupiter.api.Assertions.*;

/**
 * PostgreSQL 18 原生 BOOLEAN / JSONB 与分层契约回归测试。
 */
class MapperSqlContractTest {

    @Test
    void allMappersCarryMapperAnnotationInInfrastructurePersistence() {
        Class<?>[] mappers = {
                AlertRuleMapper.class, AuditMapper.class, DeveloperMapper.class,
                OutboxMapper.class, StrategyRadarMapper.class, SymbolMetaMapper.class,
                SymbolScoreMapper.class, UsageMapper.class, UserMapper.class,
                UserVipMapper.class, WebhookEndpointMapper.class
        };
        for (Class<?> m : mappers) {
            assertTrue(m.isAnnotationPresent(Mapper.class), m.getName() + " must carry @Mapper");
            assertEquals("com.hqpush.biz.infrastructure.persistence", m.getPackageName());
        }
    }

    @Test
    void webhookEndpointMapperUsesNativeBooleanAndJsonb() throws Exception {
        assertTrue(WebhookEndpointMapper.COLS.contains("COALESCE(quiet_hours_json::text, '') AS quietHoursJson"));
        String ownedSql = sqlOf(WebhookEndpointMapper.class.getMethod("findOwnedEnabledByIds", String.class, String.class));
        assertTrue(ownedSql.contains("enabled = TRUE"), ownedSql);
        assertTrue(ownedSql.contains("CAST(#{ids} AS uuid[])"), ownedSql);
        assertFalse(ownedSql.contains("enabled = 1"), ownedSql);

        String insertSql = sqlOf(WebhookEndpointMapper.class.getMethod("insert", WebhookEndpoint.class));
        assertTrue(insertSql.contains("CAST(#{quietHoursJson} AS jsonb)"), insertSql);
        assertTrue(insertSql.contains(", TRUE)"), insertSql);

        String updateSql = sqlOf(WebhookEndpointMapper.class.getMethod("update", WebhookEndpoint.class));
        assertTrue(updateSql.contains("quiet_hours_json = CAST(#{quietHoursJson} AS jsonb)"), updateSql);
        assertTrue(updateSql.contains("user_id = #{userId}"), updateSql);

        String delSql = sqlOf(WebhookEndpointMapper.class.getMethod("delete", String.class, String.class));
        assertTrue(delSql.contains("user_id = #{userId}"), delSql);
    }

    @Test
    void allMapperSqlsRemainPg18NativeBooleanAndJsonbCompliant() {
        Class<?>[] mappers = {
                AlertRuleMapper.class, AuditMapper.class, DeveloperMapper.class,
                OutboxMapper.class, StrategyRadarMapper.class, SymbolMetaMapper.class,
                SymbolScoreMapper.class, UsageMapper.class, UserMapper.class,
                UserVipMapper.class, WebhookEndpointMapper.class
        };
        java.util.regex.Pattern intBool = java.util.regex.Pattern.compile(
                "(?i)\\b(enabled|allow_sms|trading_hours_only|delivered|is_st|push_subscribe_changed)\\s*=\\s*[01]\\b");
        for (Class<?> mapper : mappers) {
            for (Method m : mapper.getDeclaredMethods()) {
                if (!hasSqlAnnotation(m)) {
                    continue;
                }
                String sql = sqlOf(m);
                assertFalse(intBool.matcher(sql).find(),
                        mapper.getSimpleName() + "." + m.getName() + " must not compare BOOLEAN with 0/1: " + sql);
            }
        }
        assertTrue(AlertRuleMapper.COLS.contains("\"condition\"::text AS condition"));
        assertTrue(AlertRuleMapper.COLS.contains("endpoint_ids_json::text AS endpointIdsJson"));
        assertTrue(StrategyRadarMapper.COLS.contains("condition_json::text AS conditionJson"));
        assertTrue(StrategyRadarMapper.COLS.contains("filters_json::text AS filtersJson"));
        assertTrue(StrategyRadarMapper.COLS.contains("endpoint_ids_json::text AS endpointIdsJson"));
        assertTrue(StrategyRadarMapper.COLS.contains("last_hits_json::text AS lastHitsJson"));
        assertTrue(StrategyRadarMapper.LOG_COLS.contains("symbols_json::text AS symbolsJson"));
    }

    @Test
    void developerMapperUsesNativeBooleanAndDropsHookUrlAndPlaintextQueries() throws Exception {
        String insertSql = sqlOf(DeveloperMapper.class.getMethod("insert", DeveloperConfig.class));
        assertTrue(insertSql.contains("FALSE"), insertSql);
        assertFalse(insertSql.contains("hook_url"), insertSql);
        assertFalse(DeveloperMapper.COLS.contains("hook_url"));
        assertThrows(NoSuchMethodException.class, () -> DeveloperMapper.class.getMethod("findPlaintextSecrets"));
        assertThrows(NoSuchMethodException.class,
                () -> DeveloperMapper.class.getMethod("updateSecretIfPlaintext", String.class, String.class));
    }

    @Test
    void strategyRadarMapperUsesRuleCoreOpenMarketSqlAndAtomicSkipLockedClaim() throws Exception {
        Method claim = StrategyRadarMapper.class.getMethod("claimDueActive", int.class);
        Options opts = claim.getAnnotation(Options.class);
        assertNotNull(opts);
        assertEquals(Options.FlushCachePolicy.TRUE, opts.flushCache());
        assertFalse(opts.useCache());
        String dueSql = sqlOf(claim);
        assertTrue(dueSql.contains("UPDATE strategy_radar SET next_run_at = NOW() + make_interval(secs => interval_sec)"), dueSql);
        assertTrue(dueSql.contains("FOR UPDATE SKIP LOCKED LIMIT #{limit}"), dueSql);
        assertTrue(dueSql.contains("RETURNING "), dueSql);
        assertTrue(dueSql.contains(MarketCalendar.OPEN_MARKET_SQL), dueSql);
        assertTrue(dueSql.contains("NOT trading_hours_only OR market = 'CRYPTO'"), dueSql);
        assertTrue(dueSql.contains("next_run_at IS NULL OR next_run_at <= NOW()"), dueSql);
        assertTrue(dueSql.contains("ORDER BY next_run_at ASC NULLS FIRST"), dueSql);

        String insertSql = sqlOf(StrategyRadarMapper.class.getMethod("insert", StrategyRadar.class));
        assertTrue(insertSql.contains("next_run_at"), insertSql);

        String runSql = sqlOf(StrategyRadarMapper.class.getMethod(
                "updateRunState", String.class, int.class, String.class));
        assertTrue(runSql.contains("next_run_at = NOW() + make_interval(secs => interval_sec)"), runSql);

        String keepSql = sqlOf(StrategyRadarMapper.class.getMethod("updateRunStateKeepHits", String.class, int.class));
        assertTrue(keepSql.contains("next_run_at = NOW() + make_interval(secs => interval_sec)"), keepSql);
    }

    @Test
    void userVipMapperUsesForUpdateAndDropsWebhookColumns() throws Exception {
        String lockSql = sqlOf(UserVipMapper.class.getMethod("findByUserIdForUpdate", String.class));
        assertTrue(lockSql.contains("FOR UPDATE"), lockSql);

        String upsertSql = sqlOf(UserVipMapper.class.getMethod("upsert", UserVip.class));
        assertTrue(upsertSql.contains("ON CONFLICT (user_id)"), upsertSql);
        assertFalse(upsertSql.contains("dingtalk_webhook"), upsertSql);
        assertFalse(upsertSql.contains("feishu_webhook"), upsertSql);
        assertThrows(NoSuchMethodException.class, () -> UserVipMapper.class.getMethod(
                "updateWebhooks", String.class, String.class, String.class, String.class));

        String expiredSql = sqlOf(UserVipMapper.class.getMethod("findExpired", Date.class));
        assertTrue(expiredSql.contains("LIMIT 200"), expiredSql);
        assertThrows(NoSuchMethodException.class,
                () -> UserVipMapper.class.getMethod("countActiveByUser", String.class));
    }

    @Test
    void userMapperUsesEscapedLikeForListAndCount() throws Exception {
        String listSql = sqlOf(UserMapper.class.getMethod(
                "listUsers", String.class, Integer.class, int.class, int.class));
        String countSql = sqlOf(UserMapper.class.getMethod("countUsers", String.class, Integer.class));
        assertTrue(listSql.contains("ILIKE #{pattern} ESCAPE '\\'"), listSql);
        assertTrue(countSql.contains("ILIKE #{pattern} ESCAPE '\\'"), countSql);
    }

    @Test
    void alertRuleMapperUsesReturningAndFlushCache() throws Exception {
        Method[] methods = {
                AlertRuleMapper.class.getMethod("updateReturningVersion", AlertRule.class),
                AlertRuleMapper.class.getMethod("updateStatus", String.class, String.class, int.class),
                AlertRuleMapper.class.getMethod("deleteReturningVersion", String.class, String.class)
        };
        for (Method m : methods) {
            Options opts = m.getAnnotation(Options.class);
            assertNotNull(opts);
            assertEquals(Options.FlushCachePolicy.TRUE, opts.flushCache());
            assertFalse(opts.useCache());
            String sql = sqlOf(m);
            assertTrue(sql.contains("user_id = #{userId}") && sql.contains("RETURNING version"), sql);
        }
        Method batchUpdate = AlertRuleMapper.class.getMethod(
                "batchUpdateStatus", String.class, String.class, int.class);
        Options batchOpts = batchUpdate.getAnnotation(Options.class);
        assertNotNull(batchOpts);
        assertEquals(Options.FlushCachePolicy.TRUE, batchOpts.flushCache());
        assertFalse(batchOpts.useCache());
        String batchSql = sqlOf(batchUpdate);
        assertTrue(batchSql.contains("ANY(CAST(#{ids} AS uuid[]))") && batchSql.contains("RETURNING "), batchSql);
    }

    private static boolean hasSqlAnnotation(Method m) {
        return m.isAnnotationPresent(Select.class)
                || m.isAnnotationPresent(Insert.class)
                || m.isAnnotationPresent(Update.class)
                || m.isAnnotationPresent(Delete.class);
    }

    private static String sqlOf(Method m) {
        if (m.isAnnotationPresent(Select.class)) {
            return String.join(" ", m.getAnnotation(Select.class).value());
        }
        if (m.isAnnotationPresent(Insert.class)) {
            return String.join(" ", m.getAnnotation(Insert.class).value());
        }
        if (m.isAnnotationPresent(Update.class)) {
            return String.join(" ", m.getAnnotation(Update.class).value());
        }
        if (m.isAnnotationPresent(Delete.class)) {
            return String.join(" ", m.getAnnotation(Delete.class).value());
        }
        throw new AssertionError("no SQL annotation on " + m);
    }
}
