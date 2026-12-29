package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.ForbiddenException;
import com.hqpush.biz.application.exception.QuotaExceededException;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.infrastructure.outbox.OutboxWriter;
import com.hqpush.biz.infrastructure.persistence.AlertRuleMapper;
import com.hqpush.biz.infrastructure.persistence.SymbolMetaMapper;
import com.hqpush.biz.infrastructure.persistence.UserVipMapper;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** SubscribeService 单测：规范结构化订阅、复用 CommerceService 不覆盖 channelDefault 与退订 Outbox。 */
class SubscribeServiceTest {

    private static final String UID = "uid-1";
    private final ObjectMapper om = new ObjectMapper();

    private AlertRuleMapper ruleMapper;
    private SymbolMetaMapper symbolMeta;
    private CommerceService commerce;
    private WebhookEndpointService endpointService;
    private OutboxWriter outboxWriter;
    private SubscribeService subscribe;

    @BeforeEach
    void setup() {
        ruleMapper = Mockito.mock(AlertRuleMapper.class);
        symbolMeta = Mockito.mock(SymbolMetaMapper.class);
        commerce = Mockito.mock(CommerceService.class);
        endpointService = Mockito.mock(WebhookEndpointService.class);
        outboxWriter = Mockito.mock(OutboxWriter.class);
        RuleValidator validator = new RuleValidator(ruleMapper, Mockito.mock(UserVipMapper.class), endpointService, om);
        RuleService ruleService = new RuleService(ruleMapper, validator, outboxWriter);
        subscribe = new SubscribeService(ruleMapper, symbolMeta, commerce, ruleService, validator);
    }

    private static UserVip plan(String type, int apiMax, boolean allowSms) {
        UserVip v = new UserVip();
        v.setUserId(UID);
        v.setPlanType(type);
        v.setH5MaxSub(5);
        v.setApiMaxSub(apiMax);
        v.setAllowSms(allowSms);
        v.setChannelDefault("feishu");
        return v;
    }

    @Test
    void subscribePersistsCanonicalRuleWithEndpointsAndOutbox() {
        when(commerce.planOf(UID)).thenReturn(plan("free", 20, false));
        when(ruleMapper.lockUser(UID)).thenReturn(UID);
        when(ruleMapper.countActiveByUser(UID)).thenReturn(0);
        when(endpointService.resolveOwnedEnabled(UID, List.of("ep-1"))).thenReturn(List.of(new WebhookEndpoint()));
        doAnswer(inv -> {
            inv.<AlertRule>getArgument(0).setId("rule-9");
            return 1;
        }).when(ruleMapper).insertSubscribe(any(AlertRule.class));

        AlertRule r = subscribe.subscribe(UID, "HK", "00700.HK", "PRICE_ABOVE",
                "{\"threshold\":400}", 60, "wecom", List.of("ep-1"));
        assertEquals("00700.HK", r.getSymbol());
        assertEquals("api", r.getSource());
        assertEquals("wecom", r.getChannelPrefer());
        assertEquals(List.of("ep-1"), r.getEndpointIds());
        verify(outboxWriter).writeRuleUpsert(r);
        verify(commerce).planOf(UID);
    }

    @Test
    void enforcesSymbolValidationAllowSmsAndApiQuota() {
        assertThrows(BadRequestException.class, () ->
                subscribe.subscribe(UID, "HK", "00700;DROP", "PRICE_ABOVE", "{\"threshold\":400}", 60, "email", null));

        when(symbolMeta.countListed("A_SHARE", "600519")).thenReturn(1);
        when(commerce.planOf(UID)).thenReturn(plan("free", 20, false));
        assertThrows(ForbiddenException.class, () ->
                subscribe.subscribe(UID, "A_SHARE", "600519", "PRICE_ABOVE", "{\"threshold\":1500}", 60, "sms", null));

        when(ruleMapper.countActiveByUser(UID)).thenReturn(20);
        assertThrows(QuotaExceededException.class, () ->
                subscribe.subscribe(UID, "A_SHARE", "600519", "PRICE_ABOVE", "{\"threshold\":1500}", 60, "email", null));
    }

    @Test
    void unsubscribeByKeyDeactivatesAndWritesRuleDeleteOutbox() {
        AlertRule cur = new AlertRule();
        cur.setId("rule-9");
        cur.setUserId(UID);
        cur.setMarket("A_SHARE");
        cur.setSymbol("600519");
        cur.setRuleType("PRICE_ABOVE");
        cur.setCondition("{\"threshold\":1500.0}");
        cur.setSubscribeKey("sub-1");
        when(ruleMapper.findBySubscribeKey("sub-1")).thenReturn(cur);
        when(ruleMapper.updateStatus("rule-9", UID, 0)).thenReturn(4L);

        subscribe.unsubscribeByKey(UID, "sub-1");
        verify(outboxWriter).writeRuleDelete(argThat(r -> r.getVersion() == 4L && r.getStatus() == 0));
    }
}
