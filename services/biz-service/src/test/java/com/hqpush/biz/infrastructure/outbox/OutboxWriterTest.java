package com.hqpush.biz.infrastructure.outbox;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.OutboxEvent;
import com.hqpush.biz.infrastructure.persistence.OutboxMapper;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/** OutboxWriter 强类型事件写入单测（RULE_UPSERT / RULE_DELETE / USER_DATA_DELETE）。 */
class OutboxWriterTest {

    private final ObjectMapper om = new ObjectMapper();

    private static AlertRule sampleRule(long version) {
        AlertRule r = new AlertRule();
        r.setId("rule-1");
        r.setMarket("A_SHARE");
        r.setSymbol("600519");
        r.setRuleType("PRICE_ABOVE");
        r.setCondition("{\"threshold\":1500.0}");
        r.setCooldownSec(60);
        r.setVersion(version);
        r.setEndpointIdsJson("[\"ep-1\"]");
        return r;
    }

    @Test
    void writeRuleUpsertAndDeleteProduceCanonicalEvents() throws Exception {
        OutboxMapper mapper = mock(OutboxMapper.class);
        when(mapper.insert(any())).thenReturn(1);
        OutboxWriter writer = new OutboxWriter(mapper, om);

        writer.writeRuleUpsert(sampleRule(1));
        writer.writeRuleDelete(sampleRule(2));

        ArgumentCaptor<OutboxEvent> cap = ArgumentCaptor.forClass(OutboxEvent.class);
        verify(mapper, times(2)).insert(cap.capture());

        OutboxEvent upsert = cap.getAllValues().get(0);
        assertEquals("RULE", upsert.getAggregateType());
        assertEquals("RULE_UPSERT", upsert.getEventType());
        assertEquals("rule:rule-1:v1", upsert.getEventKey());
        JsonNode upPayload = om.readTree(upsert.getPayload());
        assertEquals("UPSERT", upPayload.get("op").asText());
        assertEquals("[\"ep-1\"]", upPayload.get("endpointIdsJson").asText());

        OutboxEvent del = cap.getAllValues().get(1);
        assertEquals("RULE_DELETE", del.getEventType());
        assertEquals("rule:rule-1:v2", del.getEventKey());
        assertEquals("DELETE", om.readTree(del.getPayload()).get("op").asText());
    }

    @Test
    void writeAndMarkUserDataDelete() throws Exception {
        OutboxMapper mapper = mock(OutboxMapper.class);
        when(mapper.insert(any())).thenReturn(1);
        OutboxWriter writer = new OutboxWriter(mapper, om);

        writer.writeUserDataDelete("uid-42");
        writer.markUserDataDeletePublished("uid-42");

        ArgumentCaptor<OutboxEvent> cap = ArgumentCaptor.forClass(OutboxEvent.class);
        verify(mapper).insert(cap.capture());
        OutboxEvent ev = cap.getValue();
        assertEquals("USER", ev.getAggregateType());
        assertEquals("USER_DATA_DELETE", ev.getEventType());
        assertEquals("user-delete:uid-42", ev.getEventKey());
        assertEquals("uid-42", om.readTree(ev.getPayload()).get("user_id").asText());
        verify(mapper).markPublished("user-delete:uid-42", "USER_DATA_DELETE");
    }
}
