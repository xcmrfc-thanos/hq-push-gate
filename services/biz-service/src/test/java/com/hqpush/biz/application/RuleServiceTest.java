package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.AlertRuleMapper;
import com.hqpush.biz.domain.OutboxEvent;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.UserVipMapper;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;
import org.mockito.Mockito;

import java.util.Date;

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

        svc.delete(UID, RID);
        verify(mapper).delete(RID);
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
    void validateRejectsUnsupportedMarket() {
        AlertRule in = rule(1, 1);
        in.setMarket("INVALID");
        in.setId(null);
        when(mapper.lockUser(UID)).thenReturn(UID);
        assertThrows(RuleService.BadRequestException.class, () -> svc.create(UID, in));
        verify(mapper, never()).insert(any());
    }
}
