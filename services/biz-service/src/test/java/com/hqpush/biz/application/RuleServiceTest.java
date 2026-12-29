package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.ForbiddenException;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.application.exception.QuotaExceededException;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.infrastructure.outbox.OutboxWriter;
import com.hqpush.biz.infrastructure.persistence.AlertRuleMapper;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

import java.util.Date;
import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/**
 * 规则 CRUD 与状态流转单测（拆分 1/3）：覆盖禁止改 market/symbol、幂等启停配额、source 区分与 JSON endpointIds。
 */
class RuleServiceTest {

    private static final String UID = "uid-1";
    private static final String RID = "rule-1";
    private final ObjectMapper om = new ObjectMapper();

    private AlertRuleMapper mapper;
    private CommerceService commerce;
    private WebhookEndpointService endpointService;
    private OutboxWriter outboxWriter;
    private RuleService svc;

    @BeforeEach
    void setup() {
        mapper = Mockito.mock(AlertRuleMapper.class);
        commerce = Mockito.mock(CommerceService.class);
        endpointService = Mockito.mock(WebhookEndpointService.class);
        outboxWriter = Mockito.mock(OutboxWriter.class);
        RuleValidator validator = new RuleValidator(mapper, commerce, endpointService, om);
        svc = new RuleService(mapper, validator, outboxWriter);
    }

    private static AlertRule rule(long version, int status, String source) {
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
        r.setSource(source);
        return r;
    }

    private static UserVip vip(String plan, int h5, int api, boolean sms, Date expire) {
        UserVip v = new UserVip();
        v.setUserId(UID);
        v.setPlanType(plan);
        v.setH5MaxSub(h5);
        v.setApiMaxSub(api);
        v.setAllowSms(sms);
        v.setExpireTime(expire);
        return v;
    }

    @Test
    void createValidatesEnforcesAllowSmsNormalizesEndpointsAndWritesOutbox() throws Exception {
        when(mapper.lockUser(UID)).thenReturn(UID);
        when(mapper.countActiveByUser(UID)).thenReturn(0);
        when(commerce.planOf(UID)).thenReturn(vip("free", 5, 20, false, null));
        when(endpointService.resolveOwnedEnabled(UID, List.of("ep-1"))).thenReturn(List.of(new WebhookEndpoint()));
        doAnswer(inv -> {
            inv.<AlertRule>getArgument(0).setId(RID);
            return 1;
        }).when(mapper).insert(any(AlertRule.class));

        AlertRule smsDenied = new AlertRule();
        smsDenied.setMarket("A_SHARE");
        smsDenied.setSymbol("600519");
        smsDenied.setRuleType("PRICE_ABOVE");
        smsDenied.setCondition("{\"threshold\":1500}");
        smsDenied.setChannelPrefer("sms");
        ForbiddenException ex = assertThrows(ForbiddenException.class, () -> svc.create(UID, smsDenied));
        assertEquals(40310, ex.code());

        AlertRule ok = new AlertRule();
        ok.setMarket("A_SHARE");
        ok.setSymbol("600519");
        ok.setRuleType("PRICE_ABOVE");
        ok.setCondition("{\"threshold\":1500}");
        ok.setChannelPrefer("wecom");
        ok.setEndpointIds(List.of("ep-1", "ep-1"));
        AlertRule created = svc.create(UID, ok);

        assertEquals(1L, created.getVersion());
        assertEquals(List.of("ep-1"), created.getEndpointIds());
        verify(outboxWriter).writeRuleUpsert(created);

        // HTTP JSON 仅输出规范 endpointIds，不输出 endpointIdsJson
        JsonNode json = om.readTree(om.writeValueAsString(created));
        assertTrue(json.has("endpointIds"));
        assertFalse(json.has("endpointIdsJson"));
    }

    @Test
    void updateForbidsChangingMarketOrSymbol() {
        when(mapper.findById(RID)).thenReturn(rule(2, 1, "h5"));

        AlertRule diffMarket = new AlertRule();
        diffMarket.setMarket("HK");
        assertThrows(BadRequestException.class, () -> svc.update(UID, RID, diffMarket));

        AlertRule diffSymbol = new AlertRule();
        diffSymbol.setSymbol("000858");
        assertThrows(BadRequestException.class, () -> svc.update(UID, RID, diffSymbol));

        verify(mapper, never()).updateReturningVersion(any());
        verifyNoInteractions(outboxWriter);
    }

    @Test
    void updateDisabledRuleEmitsDeleteNotUpsert() {
        when(mapper.findById(RID)).thenReturn(rule(7, 0, "h5"));
        when(mapper.updateReturningVersion(any(AlertRule.class))).thenReturn(8L);
        AlertRule patch = new AlertRule();
        patch.setCondition("{\"threshold\":1700}");

        AlertRule updated = svc.update(UID, RID, patch);
        assertEquals(8L, updated.getVersion());
        verify(outboxWriter).writeRuleDelete(updated);
        verify(outboxWriter, never()).writeRuleUpsert(any());
    }

    @Test
    void updateStatusIsIdempotentOnActiveRuleAndRespectsApiVsH5SourceQuota() {
        // 已激活规则重复置 1 不应触发配额校验
        when(mapper.findById(RID)).thenReturn(rule(2, 1, "h5"));
        when(mapper.updateStatus(RID, UID, 1)).thenReturn(3L);
        AlertRule idem = svc.updateStatus(UID, RID, 1);
        assertEquals(3L, idem.getVersion());
        verify(mapper, never()).lockUser(anyString());
        verify(mapper, never()).countActiveByUser(anyString());

        // 0 -> 1 激活 API 规则时按 api_max_sub(20) 而非 h5_max_sub(5) 校验
        when(mapper.findById(RID)).thenReturn(rule(3, 0, "api"));
        when(commerce.planOf(UID)).thenReturn(vip("free", 5, 20, false, null));
        when(mapper.countActiveByUser(UID)).thenReturn(10);
        when(mapper.updateStatus(RID, UID, 1)).thenReturn(4L);
        AlertRule apiEnabled = svc.updateStatus(UID, RID, 1);
        assertEquals(1, apiEnabled.getStatus());
        verify(mapper).lockUser(UID);
        verify(outboxWriter, times(2)).writeRuleUpsert(any());

        // 0 -> 1 激活 H5 规则达到 h5_max_sub(5) 时拦截
        when(mapper.findById(RID)).thenReturn(rule(4, 0, "h5"));
        when(mapper.countActiveByUser(UID)).thenReturn(5);
        assertThrows(QuotaExceededException.class, () -> svc.updateStatus(UID, RID, 1));
    }

    @Test
    void deleteAndBatchUpdateStatusHandleMissingAndValidation() {
        when(mapper.findById(RID)).thenReturn(rule(5, 1, "h5"));
        when(mapper.deleteReturningVersion(RID, UID)).thenReturn(5L);
        svc.delete(UID, RID);
        verify(outboxWriter).writeRuleDelete(argThat(r -> r.getVersion() == 6L));

        when(mapper.deleteReturningVersion(RID, UID)).thenReturn(null);
        assertThrows(NotFoundException.class, () -> svc.delete(UID, RID));

        assertThrows(BadRequestException.class, () -> svc.batchUpdateStatus(UID, List.of(), 0));
        assertThrows(BadRequestException.class, () -> svc.batchUpdateStatus(UID, List.of(RID), 2));
    }

    @Test
    void batchUpdateStatusUsesSingleLockSingleVipLoadAndBatchSql() {
        AlertRule r1 = rule(1, 0, "h5");
        r1.setId("r-1");
        AlertRule r2 = rule(2, 0, "h5");
        r2.setId("r-2");
        AlertRule u1 = rule(2, 1, "h5");
        u1.setId("r-1");
        AlertRule u2 = rule(3, 1, "h5");
        u2.setId("r-2");

        when(mapper.lockUser(UID)).thenReturn(UID);
        when(mapper.findByIdsAndUser(UID, "{\"r-1\",\"r-2\"}")).thenReturn(List.of(r2, r1));
        when(commerce.planOf(UID)).thenReturn(vip("free", 5, 20, false, null));
        when(mapper.countActiveByUser(UID)).thenReturn(3);
        when(mapper.batchUpdateStatus(UID, "{\"r-1\",\"r-2\"}", 1)).thenReturn(List.of(u2, u1));

        List<AlertRule> out = svc.batchUpdateStatus(UID, List.of("r-1", "r-2", "r-1"), 1);
        assertEquals(List.of("r-1", "r-2"), out.stream().map(AlertRule::getId).toList());
        verify(mapper, times(1)).lockUser(UID);
        verify(commerce, times(1)).planOf(UID);
        verify(mapper, times(1)).countActiveByUser(UID);
        verify(mapper, times(1)).findByIdsAndUser(UID, "{\"r-1\",\"r-2\"}");
        verify(mapper, times(1)).batchUpdateStatus(UID, "{\"r-1\",\"r-2\"}", 1);
        verify(outboxWriter, times(1)).writeRuleStatusBatch(out, true);
        verify(mapper, never()).findById(anyString());
        verify(mapper, never()).updateStatus(anyString(), anyString(), anyInt());

        // 超过配额时拒绝批量激活且不执行 batchUpdateStatus
        when(mapper.countActiveByUser(UID)).thenReturn(4);
        assertThrows(QuotaExceededException.class, () -> svc.batchUpdateStatus(UID, List.of("r-1", "r-2"), 1));
    }
}
