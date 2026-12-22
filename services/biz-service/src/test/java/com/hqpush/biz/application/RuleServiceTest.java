package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.AlertRuleMapper;
import com.hqpush.biz.domain.OutboxEvent;
import com.hqpush.biz.domain.SymbolMetaMapper;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.UserVipMapper;
import com.hqpush.biz.domain.WebhookEndpoint;
import org.apache.ibatis.annotations.Insert;
import org.apache.ibatis.annotations.Options;
import org.apache.ibatis.annotations.Select;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;
import org.mockito.Mockito;

import java.util.Date;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** 规则变更 outbox 契约 K2：全量字段 + version 来自 DB 递增（create=1/update RETURNING）。 */
class RuleServiceTest {

    private static final String UID = "uid-1";
    private static final String RID = "rule-1";
    private final ObjectMapper om = new ObjectMapper();

    private AlertRuleMapper mapper;
    private UserVipMapper vip;
    private RuleService svc;

    @BeforeEach
    void setup() {
        mapper = Mockito.mock(AlertRuleMapper.class);
        vip = Mockito.mock(UserVipMapper.class);
        svc = new RuleService(mapper, vip);
    }

    private static AlertRule rule(long version, int status) {
        AlertRule r = new AlertRule();
        r.setId(RID);
        r.setUserId(UID);
        r.setMarket("A_SHARE");
        r.setSymbol("600519");
        r.setRuleType("PRICE_ABOVE");
        r.setCondition("{\"threshold\":1500.0}");
        r.setCooldownSec(60);
        r.setStatus(status);
        r.setVersion(version);
        return r;
    }

    private static UserVip vip(String plan, int h5Max, Date expire) {
        UserVip v = new UserVip();
        v.setUserId(UID);
        v.setPlanType(plan);
        v.setH5MaxSub(h5Max);
        v.setApiMaxSub(50);
        v.setAllowSms(true);
        v.setExpireTime(expire);
        return v;
    }

    private OutboxEvent captureSingleOutbox() {
        ArgumentCaptor<OutboxEvent> cap = ArgumentCaptor.forClass(OutboxEvent.class);
        verify(mapper).insertOutbox(cap.capture());
        return cap.getValue();
    }

    private JsonNode payloadOf(OutboxEvent e) throws Exception {
        return om.readTree(e.getPayload());
    }

    @Test
    void createWritesVersion1AndFullPayload() throws Exception {
        when(mapper.lockUser(UID)).thenReturn(UID);
        when(mapper.countActiveByUser(UID)).thenReturn(0);
        when(vip.findByUserId(UID)).thenReturn(null);
        doAnswer(inv -> {
            inv.<AlertRule>getArgument(0).setId(RID);
            return 1;
        }).when(mapper).insert(any(AlertRule.class));

        AlertRule in = new AlertRule();
        in.setMarket("A_SHARE");
        in.setSymbol("600519");
        in.setRuleType("PRICE_ABOVE");
        in.setCondition("{\"threshold\":1500}");
        in.setCooldownSec(60);

        AlertRule created = svc.create(UID, in);
        assertEquals(1L, created.getVersion());
        OutboxEvent e = captureSingleOutbox();
        assertEquals("RULE_UPSERT", e.getEventType());
        assertEquals("rule:" + RID + ":v1", e.getEventKey());
        JsonNode p = payloadOf(e);
        assertEquals(RID, p.get("ruleId").asText());
        assertEquals(1, p.get("version").asLong());
        assertEquals("UPSERT", p.get("op").asText());
        assertEquals("A_SHARE", p.get("market").asText());
        assertEquals("600519", p.get("symbol").asText());
        assertEquals("PRICE_ABOVE", p.get("ruleType").asText());
        assertTrue(p.get("condition").asText().contains("threshold"));
        assertEquals(60, p.get("cooldownSec").asInt());
    }

    @Test
    void updateUsesReturningVersionAndWritesFullPayload() throws Exception {
        AlertRule cur = rule(3, 1);
        when(mapper.findById(RID)).thenReturn(cur);
        when(mapper.updateReturningVersion(any(AlertRule.class))).thenReturn(4L);

        AlertRule in = new AlertRule();
        in.setMarket("A_SHARE");
        in.setSymbol("600519");
        in.setRuleType("PRICE_ABOVE");
        in.setCondition("{\"threshold\":1600}");
        in.setCooldownSec(90);

        AlertRule updated = svc.update(UID, RID, in);
        assertEquals(4L, updated.getVersion());
        OutboxEvent e = captureSingleOutbox();
        assertEquals("RULE_UPSERT", e.getEventType());
        assertEquals("rule:" + RID + ":v4", e.getEventKey());
        JsonNode p = payloadOf(e);
        assertEquals(4, p.get("version").asLong());
        assertEquals("UPSERT", p.get("op").asText());
        assertEquals("PRICE_ABOVE", p.get("ruleType").asText());
        assertEquals("A_SHARE", p.get("market").asText());
        assertEquals("600519", p.get("symbol").asText());
        assertEquals(90, p.get("cooldownSec").asInt());
        assertTrue(p.get("condition").asText().contains("1600"));
    }

    @Test
    void disableWritesFullRuleDeleteWithIncrementedVersion() throws Exception {
        AlertRule cur = rule(2, 1);
        when(mapper.findById(RID)).thenReturn(cur);
        when(mapper.updateStatus(RID, UID, 0)).thenReturn(3L);

        AlertRule out = svc.updateStatus(UID, RID, 0);
        assertEquals(0, out.getStatus());
        assertEquals(3L, out.getVersion());
        OutboxEvent e = captureSingleOutbox();
        assertEquals("RULE_DELETE", e.getEventType());
        assertEquals("rule:" + RID + ":v3", e.getEventKey());
        JsonNode p = payloadOf(e);
        assertEquals(RID, p.get("ruleId").asText());
        assertEquals(3, p.get("version").asLong());
        assertEquals("DELETE", p.get("op").asText());
        assertEquals("A_SHARE", p.get("market").asText());
        assertEquals("600519", p.get("symbol").asText());
        assertEquals("PRICE_ABOVE", p.get("ruleType").asText());
        assertTrue(p.get("condition").asText().contains("threshold"));
        assertEquals(60, p.get("cooldownSec").asInt());
    }

    @Test
    void reEnableChecksQuotaAndExpiredVipTreatedAsFree() {
        AlertRule cur = rule(2, 0);
        when(mapper.findById(RID)).thenReturn(cur);
        // vip3 但 expire_time 已过期 -> 立即按 free（h5Max=5）处理
        when(vip.findByUserId(UID)).thenReturn(vip("vip3", 50, new Date(System.currentTimeMillis() - 60_000)));
        when(mapper.countActiveByUser(UID)).thenReturn(5);

        assertThrows(RuleService.QuotaExceededException.class, () -> svc.updateStatus(UID, RID, 1));
        verify(mapper).lockUser(UID);
        verify(mapper, never()).updateStatus(anyString(), anyString(), anyInt());
        verify(mapper, never()).insertOutbox(any());
    }

    @Test
    void reEnableWritesFullUpsertWhenQuotaAvailable() throws Exception {
        AlertRule cur = rule(2, 0);
        when(mapper.findById(RID)).thenReturn(cur);
        when(vip.findByUserId(UID)).thenReturn(vip("vip1", 10, new Date(System.currentTimeMillis() + 3600_000)));
        when(mapper.countActiveByUser(UID)).thenReturn(0);
        when(mapper.updateStatus(RID, UID, 1)).thenReturn(3L);

        svc.updateStatus(UID, RID, 1);
        OutboxEvent e = captureSingleOutbox();
        assertEquals("RULE_UPSERT", e.getEventType());
        assertEquals("rule:" + RID + ":v3", e.getEventKey());
        JsonNode p = payloadOf(e);
        assertEquals(3, p.get("version").asLong());
        assertEquals("UPSERT", p.get("op").asText());
    }

    @Test
    void deleteWritesFullRuleDeleteWithNextVersion() throws Exception {
        AlertRule cur = rule(5, 1);
        when(mapper.findById(RID)).thenReturn(cur);
        when(mapper.deleteReturningVersion(RID, UID)).thenReturn(5L);

        svc.delete(UID, RID);
        verify(mapper).deleteReturningVersion(RID, UID);
        OutboxEvent e = captureSingleOutbox();
        assertEquals("RULE_DELETE", e.getEventType());
        assertEquals("rule:" + RID + ":v6", e.getEventKey());
        JsonNode p = payloadOf(e);
        assertEquals(6, p.get("version").asLong());
        assertEquals("DELETE", p.get("op").asText());
        assertEquals("A_SHARE", p.get("market").asText());
        assertEquals("600519", p.get("symbol").asText());
        assertEquals("PRICE_ABOVE", p.get("ruleType").asText());
        assertTrue(p.get("condition").asText().contains("threshold"));
        assertEquals(60, p.get("cooldownSec").asInt());
    }

    @Test
    void updateDisabledRuleEmitsDeleteNotUpsertWithReturnedVersion() throws Exception {
        AlertRule cur = rule(7, 0);
        when(mapper.findById(RID)).thenReturn(cur);
        when(mapper.updateReturningVersion(any(AlertRule.class))).thenReturn(8L);
        AlertRule in = new AlertRule();
        in.setCondition("{\"threshold\":1700}");
        in.setCooldownSec(30);

        AlertRule updated = svc.update(UID, RID, in);
        assertEquals(8L, updated.getVersion());
        assertEquals(0, updated.getStatus());
        OutboxEvent e = captureSingleOutbox();
        assertEquals("RULE_DELETE", e.getEventType());
        assertEquals("rule:" + RID + ":v8", e.getEventKey());
        JsonNode p = payloadOf(e);
        assertEquals(8, p.get("version").asLong());
        assertEquals("DELETE", p.get("op").asText());
        assertEquals("A_SHARE", p.get("market").asText());
        assertEquals("600519", p.get("symbol").asText());
        assertEquals("PRICE_ABOVE", p.get("ruleType").asText());
        assertTrue(p.get("condition").asText().contains("1700"));
        assertEquals(30, p.get("cooldownSec").asInt());
    }

    @Test
    void updateThrowsNotFoundAndSkipsOutboxWhenReturningNull() {
        AlertRule cur = rule(3, 1);
        when(mapper.findById(RID)).thenReturn(cur);
        when(mapper.updateReturningVersion(any(AlertRule.class))).thenReturn(null);
        AlertRule in = new AlertRule();
        in.setCooldownSec(60);

        assertThrows(RuleService.NotFoundException.class, () -> svc.update(UID, RID, in));
        verify(mapper, never()).insertOutbox(any());
    }

    @Test
    void updateStatusThrowsNotFoundAndSkipsOutboxWhenReturningNull() {
        AlertRule cur = rule(3, 1);
        when(mapper.findById(RID)).thenReturn(cur);
        when(mapper.updateStatus(RID, UID, 0)).thenReturn(null);

        assertThrows(RuleService.NotFoundException.class, () -> svc.updateStatus(UID, RID, 0));
        verify(mapper, never()).insertOutbox(any());
    }

    @Test
    void deleteThrowsNotFoundAndSkipsOutboxWhenRowVanished() {
        AlertRule cur = rule(5, 1);
        when(mapper.findById(RID)).thenReturn(cur);
        when(mapper.deleteReturningVersion(RID, UID)).thenReturn(null);

        assertThrows(RuleService.NotFoundException.class, () -> svc.delete(UID, RID));
        verify(mapper, never()).insertOutbox(any());
    }

    @Test
    void mapperUpdateDeleteSqlUsesUserScopeReturningAndCacheRefresh() throws Exception {
        var updateM = AlertRuleMapper.class.getMethod("updateReturningVersion", AlertRule.class);
        var statusM = AlertRuleMapper.class.getMethod("updateStatus", String.class, String.class, int.class);
        var deleteM = AlertRuleMapper.class.getMethod("deleteReturningVersion", String.class, String.class);
        for (var m : new java.lang.reflect.Method[]{updateM, statusM, deleteM}) {
            Options opts = m.getAnnotation(Options.class);
            assertNotNull(opts);
            assertEquals(Options.FlushCachePolicy.TRUE, opts.flushCache());
            assertFalse(opts.useCache());
            String sql = String.join(" ", m.getAnnotation(Select.class).value());
            assertTrue(sql.contains("user_id = #{userId}"), sql);
            assertTrue(sql.contains("RETURNING version"), sql);
        }
        assertTrue(String.join(" ", deleteM.getAnnotation(Select.class).value())
                .contains("AND user_id = #{userId}"));
    }


    @Test
    void createPersistsWecomAndNormalizedEndpointIdsJson() {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        WebhookEndpointService endpointService = Mockito.mock(WebhookEndpointService.class);
        RuleService service = new RuleService(mapper, vipMapper, endpointService, om);
        when(mapper.lockUser(UID)).thenReturn(UID);
        when(vipMapper.findByUserId(UID)).thenReturn(null);
        when(mapper.countActiveByUser(UID)).thenReturn(0);
        when(endpointService.resolveOwnedEnabled(eq(UID), eq(List.of("ep-1", "ep-2"))))
                .thenReturn(List.of(new WebhookEndpoint(), new WebhookEndpoint()));
        doAnswer(inv -> {
            inv.<AlertRule>getArgument(0).setId(RID);
            return 1;
        }).when(mapper).insert(any(AlertRule.class));

        AlertRule in = new AlertRule();
        in.setMarket("A_SHARE");
        in.setSymbol("600519");
        in.setRuleType("PRICE_ABOVE");
        in.setCondition("{\"threshold\":1500}");
        in.setCooldownSec(60);
        in.setChannelPrefer(" WECOM ");
        in.setEndpointIds(List.of("ep-1", "ep-2", "ep-1"));

        AlertRule created = service.create(UID, in);
        assertEquals("wecom", created.getChannelPrefer());
        assertEquals("[\"ep-1\",\"ep-2\"]", created.getEndpointIdsJson());
        verify(endpointService).resolveOwnedEnabled(UID, List.of("ep-1", "ep-2"));
    }

    @Test
    void createRejectsInvalidChannelPreferAndForeignEndpoint() {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        WebhookEndpointService endpointService = Mockito.mock(WebhookEndpointService.class);
        RuleService service = new RuleService(mapper, vipMapper, endpointService, om);

        AlertRule badChannel = new AlertRule();
        badChannel.setMarket("A_SHARE");
        badChannel.setSymbol("600519");
        badChannel.setRuleType("PRICE_ABOVE");
        badChannel.setCondition("{\"threshold\":1500}");
        badChannel.setChannelPrefer("telegram");
        assertThrows(RuleService.BadRequestException.class, () -> service.create(UID, badChannel));

        AlertRule badEndpoint = new AlertRule();
        badEndpoint.setMarket("A_SHARE");
        badEndpoint.setSymbol("600519");
        badEndpoint.setRuleType("PRICE_ABOVE");
        badEndpoint.setCondition("{\"threshold\":1500}");
        badEndpoint.setEndpointIds(List.of("ep-foreign"));
        when(endpointService.resolveOwnedEnabled(eq(UID), eq(List.of("ep-foreign")))).thenReturn(List.of());
        assertThrows(RuleService.BadRequestException.class, () -> service.create(UID, badEndpoint));
        verify(mapper, never()).insert(any());
    }

    @Test
    void updatePreservesEndpointsWhenAbsentAndUpdatesWhenProvided() {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        WebhookEndpointService endpointService = Mockito.mock(WebhookEndpointService.class);
        RuleService service = new RuleService(mapper, vipMapper, endpointService, om);

        AlertRule cur = rule(3, 1);
        cur.setEndpointIdsJson("[\"ep-1\"]");
        when(mapper.findById(RID)).thenReturn(cur);
        when(mapper.updateReturningVersion(any(AlertRule.class))).thenReturn(4L);

        AlertRule patch = new AlertRule();
        patch.setCondition("{\"threshold\":1600}");
        patch.setCooldownSec(90);
        AlertRule updated = service.update(UID, RID, patch);
        assertEquals("[\"ep-1\"]", updated.getEndpointIdsJson());
        verify(endpointService, never()).resolveOwnedEnabled(anyString(), anyList());

        AlertRule cur2 = rule(4, 1);
        cur2.setEndpointIdsJson("[\"ep-1\"]");
        when(mapper.findById(RID)).thenReturn(cur2);
        when(endpointService.resolveOwnedEnabled(eq(UID), eq(List.of("ep-2"))))
                .thenReturn(List.of(new WebhookEndpoint()));
        when(mapper.updateReturningVersion(any(AlertRule.class))).thenReturn(5L);
        AlertRule patch2 = new AlertRule();
        patch2.setEndpointIds(List.of("ep-2"));
        AlertRule updated2 = service.update(UID, RID, patch2);
        assertEquals("[\"ep-2\"]", updated2.getEndpointIdsJson());
    }

    @Test
    void mapperReadsWritesEndpointIdsJsonAndKeepsBackwardCompatibleListByUser() throws Exception {
        assertNotNull(AlertRuleMapper.class.getMethod("listByUser", String.class));
        var paged = AlertRuleMapper.class.getMethod("listByUserPaged", String.class, int.class, int.class);
        String pagedSql = String.join(" ", paged.getAnnotation(Select.class).value());
        assertTrue(pagedSql.contains("LIMIT #{limit}"));
        assertTrue(pagedSql.contains("OFFSET #{offset}"));
        assertTrue(pagedSql.contains("endpoint_ids_json"));

        String insertSql = String.join(" ", AlertRuleMapper.class
                .getMethod("insert", AlertRule.class).getAnnotation(Insert.class).value());
        assertTrue(insertSql.contains("endpoint_ids_json"));
        String updSql = String.join(" ", AlertRuleMapper.class
                .getMethod("updateReturningVersion", AlertRule.class).getAnnotation(Select.class).value());
        assertTrue(updSql.contains("endpoint_ids_json"));
        assertTrue(AlertRule.class.getMethod("getEndpointIdsJson") != null);
    }

    @Test
    void subscribeConditionRejectsIllegalStockCodeAcrossAllMarkets() {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        SymbolMetaMapper symbolMeta = Mockito.mock(SymbolMetaMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        SubscribeService subscribe = new SubscribeService(mapper, vipMapper, symbolMeta, cache);
        String[][] bad = {
                {"HK", "00700;DROP"}, {"US", "AAPL\"x"}, {"CRYPTO", "BTC/USDT"},
                {"A_SHARE", "600519<script>"}, {"HK", "  "}
        };
        for (String[] pair : bad) {
            assertThrows(SubscribeService.BadRequestException.class, () ->
                    subscribe.subscribeCondition(UID, pair[0], pair[1], "PRICE_ABOVE",
                            "{\"threshold\":100}", 60, "email"));
        }
        verify(mapper, never()).insertSubscribe(any());
    }

    @Test
    void subscribeConditionPersistsWecomEndpointIdsAndValidJacksonOutbox() throws Exception {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        SymbolMetaMapper symbolMeta = Mockito.mock(SymbolMetaMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        WebhookEndpointService endpointService = Mockito.mock(WebhookEndpointService.class);
        RuleService ruleService = new RuleService(mapper, vipMapper, endpointService, om);
        SubscribeService subscribe = new SubscribeService(mapper, vipMapper, symbolMeta, cache,
                ruleService, endpointService, om);
        when(mapper.lockUser(UID)).thenReturn(UID);
        when(mapper.countActiveByUser(UID)).thenReturn(0);
        when(cache.planType(UID)).thenReturn("free");
        when(endpointService.resolveOwnedEnabled(eq(UID), eq(List.of("ep-1"))))
                .thenReturn(List.of(new WebhookEndpoint()));
        doAnswer(inv -> {
            inv.<AlertRule>getArgument(0).setId(RID);
            return 1;
        }).when(mapper).insertSubscribe(any(AlertRule.class));

        AlertRule r = subscribe.subscribeCondition(UID, "HK", "00700.HK", "PRICE_ABOVE",
                "{\"threshold\":400}", 60, "wecom", List.of("ep-1"));
        assertEquals("00700.HK", r.getSymbol());
        assertEquals("wecom", r.getChannelPrefer());
        assertEquals("[\"ep-1\"]", r.getEndpointIdsJson());
        assertEquals("api", r.getSource());
        OutboxEvent e = captureSingleOutboxFor(mapper);
        assertEquals("RULE_UPSERT", e.getEventType());
        JsonNode payload = om.readTree(e.getPayload());
        assertEquals("UPSERT", payload.get("op").asText());
        assertEquals("00700.HK", payload.get("symbol").asText());
        assertEquals("[\"ep-1\"]", payload.get("endpointIdsJson").asText());
    }

    @Test
    void subscribeConditionRejectsInvalidChannelPrefer() {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        SymbolMetaMapper symbolMeta = Mockito.mock(SymbolMetaMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        SubscribeService subscribe = new SubscribeService(mapper, vipMapper, symbolMeta, cache);
        when(mapper.lockUser(UID)).thenReturn(UID);
        assertThrows(SubscribeService.BadRequestException.class, () ->
                subscribe.subscribeCondition(UID, "HK", "00700.HK", "PRICE_ABOVE",
                        "{\"threshold\":400}", 60, "telegram"));
        verify(mapper, never()).insertSubscribe(any());
    }

    @Test
    void subscribeConditionRejectsWhenApiQuotaExceeded() {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        SymbolMetaMapper symbolMeta = Mockito.mock(SymbolMetaMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        SubscribeService subscribe = new SubscribeService(mapper, vipMapper, symbolMeta, cache);
        when(mapper.lockUser(UID)).thenReturn(UID);
        when(cache.planType(UID)).thenReturn("free");
        when(mapper.countActiveByUser(UID)).thenReturn(20);
        assertThrows(SubscribeService.QuotaExceededException.class, () ->
                subscribe.subscribeCondition(UID, "HK", "00700.HK", "PRICE_ABOVE",
                        "{\"threshold\":400}", 60, "email"));
        verify(mapper, never()).insertSubscribe(any());
        verify(mapper, never()).insertOutbox(any());
    }

    @Test
    void unsubscribeByKeyDeactivatesAndEmitsDeleteOutbox() throws Exception {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        SymbolMetaMapper symbolMeta = Mockito.mock(SymbolMetaMapper.class);
        VipCache cache = Mockito.mock(VipCache.class);
        SubscribeService subscribe = new SubscribeService(mapper, vipMapper, symbolMeta, cache);
        AlertRule cur = rule(3, 1);
        cur.setSubscribeKey("sub-1");
        when(mapper.findBySubscribeKey("sub-1")).thenReturn(cur);
        when(mapper.findById(RID)).thenReturn(cur);
        when(mapper.updateStatus(RID, UID, 0)).thenReturn(4L);

        subscribe.unsubscribeByKey(UID, "sub-1");
        OutboxEvent e = captureSingleOutboxFor(mapper);
        assertEquals("RULE_DELETE", e.getEventType());
        assertEquals("rule:" + RID + ":v4", e.getEventKey());
        JsonNode payload = om.readTree(e.getPayload());
        assertEquals("DELETE", payload.get("op").asText());
        assertEquals(4, payload.get("version").asLong());
    }

    private OutboxEvent captureSingleOutboxFor(AlertRuleMapper mapper) {
        ArgumentCaptor<OutboxEvent> cap = ArgumentCaptor.forClass(OutboxEvent.class);
        verify(mapper).insertOutbox(cap.capture());
        return cap.getValue();
    }

    @Test
    void validateRejectsUnsupportedMarket() {
        AlertRule in = rule(1, 1);
        in.setMarket("INVALID");
        in.setId(null);
        when(mapper.lockUser(UID)).thenReturn(UID);
        assertThrows(RuleService.BadRequestException.class, () -> svc.create(UID, in));
        verify(mapper, never()).insert(any());
    }

    @Test
    void dryRunEvaluatesPriceAboveFromRedisSnapshot() {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        WebhookEndpointService endpointService = Mockito.mock(WebhookEndpointService.class);
        QuoteService quoteService = Mockito.mock(QuoteService.class);
        when(quoteService.snapshot("A_SHARE", List.of("600519"))).thenReturn(List.of(
                Map.of("last", "1500", "pct", "3.5", "vol", "1000", "amount", "200000")));
        RuleService service = new RuleService(mapper, vipMapper, endpointService, om, quoteService);

        Map<String, Object> hit = service.dryRun("a_share", " 600519 ", "price_above",
                "{\"threshold\":1400}");
        assertEquals(true, hit.get("matched"));
        assertEquals(1500.0, hit.get("currentPrice"));
        assertEquals(3.5, hit.get("currentPct"));
        assertEquals(1000.0, hit.get("currentVolume"));
        assertEquals(200000.0, hit.get("currentAmount"));
        assertNotNull(hit.get("reason"));

        Map<String, Object> miss = service.dryRun("A_SHARE", "600519", "PRICE_ABOVE",
                "{\"threshold\":1600}");
        assertEquals(false, miss.get("matched"));
        verify(quoteService, times(2)).snapshot("A_SHARE", List.of("600519"));
        verify(mapper, never()).insert(any());
        verify(mapper, never()).insertOutbox(any());
    }

    @Test
    void dryRunReportsMissingSnapshotAndValidatesCondition() {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        WebhookEndpointService endpointService = Mockito.mock(WebhookEndpointService.class);
        QuoteService quoteService = Mockito.mock(QuoteService.class);
        when(quoteService.snapshot("A_SHARE", List.of("600519"))).thenReturn(List.of());
        RuleService service = new RuleService(mapper, vipMapper, endpointService, om, quoteService);

        Map<String, Object> miss = service.dryRun("A_SHARE", "600519", "PRICE_ABOVE",
                "{\"threshold\":1400}");
        assertEquals(false, miss.get("matched"));
        assertTrue(String.valueOf(miss.get("reason")).contains("no quote snapshot"));
        assertNull(miss.get("currentPrice"));

        assertThrows(RuleService.BadRequestException.class, () ->
                service.dryRun("A_SHARE", "600519", "PRICE_ABOVE", "{\"threshold\":-1}"));
        assertThrows(RuleService.BadRequestException.class, () ->
                service.dryRun("INVALID", "600519", "PRICE_ABOVE", "{\"threshold\":1}"));
    }

    @Test
    void dryRunSupportsIndicatorsAmplitudeAndPctChange() {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        WebhookEndpointService endpointService = Mockito.mock(WebhookEndpointService.class);
        QuoteService quoteService = Mockito.mock(QuoteService.class);
        when(quoteService.snapshot("A_SHARE", List.of("600519"))).thenReturn(List.of(
                Map.of("last", "1550", "pre_close", "1400", "pct", "10.71",
                        "amplitude", "6.5", "vol", "100", "amount", "500")));
        RuleService service = new RuleService(mapper, vipMapper, endpointService, om, quoteService);

        assertEquals(true, service.dryRun("A_SHARE", "600519", "INDICATOR",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":5}").get("matched"));
        assertEquals(false, service.dryRun("A_SHARE", "600519", "INDICATOR",
                "{\"indicator\":\"AMPLITUDE\",\"op\":\">\",\"value\":8}").get("matched"));
        assertEquals(true, service.dryRun("A_SHARE", "600519", "PCT_CHANGE",
                "{\"threshold\":9.8,\"direction\":\"up\",\"limit\":true}").get("matched"));
        assertEquals(true, service.dryRun("A_SHARE", "600519", "INDICATOR",
                "{\"indicator\":\"LIMIT_UP\",\"threshold\":9.8}").get("matched"));
    }

    @Test
    void batchUpdateStatusUpdatesAllIdsAndWritesOutboxPerRule() throws Exception {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        RuleService service = new RuleService(mapper, vipMapper);
        AlertRule r1 = rule(2, 1);
        AlertRule r2 = rule(3, 1);
        r2.setId("rule-2");
        when(mapper.findById(RID)).thenReturn(r1);
        when(mapper.findById("rule-2")).thenReturn(r2);
        when(mapper.updateStatus(RID, UID, 0)).thenReturn(3L);
        when(mapper.updateStatus("rule-2", UID, 0)).thenReturn(4L);

        List<AlertRule> updated = service.batchUpdateStatus(UID, List.of(RID, "rule-2", RID), 0);
        assertEquals(2, updated.size());
        assertEquals(0, updated.get(0).getStatus());
        assertEquals(3L, updated.get(0).getVersion());
        assertEquals(4L, updated.get(1).getVersion());
        verify(mapper).updateStatus(RID, UID, 0);
        verify(mapper).updateStatus("rule-2", UID, 0);
        ArgumentCaptor<OutboxEvent> cap = ArgumentCaptor.forClass(OutboxEvent.class);
        verify(mapper, times(2)).insertOutbox(cap.capture());
        assertEquals(List.of("RULE_DELETE", "RULE_DELETE"),
                cap.getAllValues().stream().map(OutboxEvent::getEventType).toList());
    }

    @Test
    void batchUpdateStatusRejectsInvalidStatusTooManyIdsAndMissingIds() {
        AlertRuleMapper mapper = Mockito.mock(AlertRuleMapper.class);
        UserVipMapper vipMapper = Mockito.mock(UserVipMapper.class);
        RuleService service = new RuleService(mapper, vipMapper);
        assertThrows(RuleService.BadRequestException.class, () ->
                service.batchUpdateStatus(UID, List.of(RID), 2));
        assertThrows(RuleService.BadRequestException.class, () ->
                service.batchUpdateStatus(UID, List.of(), 0));
        List<String> tooMany = new java.util.ArrayList<>();
        for (int i = 0; i < 51; i++) {
            tooMany.add("rule-" + i);
        }
        assertThrows(RuleService.BadRequestException.class, () ->
                service.batchUpdateStatus(UID, tooMany, 0));
        verify(mapper, never()).findById(anyString());
        verify(mapper, never()).updateStatus(anyString(), anyString(), anyInt());
    }
}
