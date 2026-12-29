package com.hqpush.biz.infrastructure.outbox;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.OutboxEvent;
import com.hqpush.biz.infrastructure.persistence.OutboxMapper;
import org.springframework.stereotype.Component;

import java.util.ArrayList;
import java.util.List;

/**
 * 强类型事务发件箱写入器（Unit-of-Work 伴随写入），统一承载
 * {@code RULE_UPSERT}、{@code RULE_DELETE} 与 {@code USER_DATA_DELETE} 三类事件。
 */
@Component
public class OutboxWriter {

    public static final String AGGREGATE_RULE = "RULE";
    public static final String AGGREGATE_USER = "USER";
    public static final String EVENT_RULE_UPSERT = "RULE_UPSERT";
    public static final String EVENT_RULE_DELETE = "RULE_DELETE";
    public static final String EVENT_USER_DATA_DELETE = "USER_DATA_DELETE";

    private final OutboxMapper outboxMapper;
    private final ObjectMapper objectMapper;

    public OutboxWriter(OutboxMapper outboxMapper, ObjectMapper objectMapper) {
        this.outboxMapper = outboxMapper;
        this.objectMapper = objectMapper;
    }

    /** 写入规则新增或更新事件（须在业务事务内调用）。 */
    public int writeRuleUpsert(AlertRule rule) {
        return writeRuleEvent(rule, EVENT_RULE_UPSERT, "UPSERT");
    }

    /** 写入规则停用或删除事件（须在业务事务内调用）。 */
    public int writeRuleDelete(AlertRule rule) {
        return writeRuleEvent(rule, EVENT_RULE_DELETE, "DELETE");
    }

    /** 批量写入规则启停 Outbox 事件（单次批量 INSERT，须在业务事务内调用）。 */
    public int writeRuleStatusBatch(List<AlertRule> rules, boolean active) {
        if (rules == null || rules.isEmpty()) {
            return 0;
        }
        String eventType = active ? EVENT_RULE_UPSERT : EVENT_RULE_DELETE;
        String op = active ? "UPSERT" : "DELETE";
        List<OutboxEvent> events = new ArrayList<>(rules.size());
        for (AlertRule rule : rules) {
            events.add(buildRuleEvent(rule, eventType, op));
        }
        return outboxMapper.insertBatch(events);
    }

    /** 写入账号注销跨服务补偿事件（须在本地删除事务内调用）。 */
    public int writeUserDataDelete(String userId) {
        ObjectNode payload = objectMapper.createObjectNode().put("user_id", userId);
        OutboxEvent event = new OutboxEvent();
        event.setAggregateType(AGGREGATE_USER);
        event.setAggregateId(userId);
        event.setEventType(EVENT_USER_DATA_DELETE);
        event.setEventKey(userDeleteKey(userId));
        event.setPayload(payload.toString());
        return outboxMapper.insert(event);
    }

    /** 将账号注销补偿事件标记为已发布（快速同步清理 notify 成功后调用）。 */
    public int markUserDataDeletePublished(String userId) {
        return outboxMapper.markPublished(userDeleteKey(userId), EVENT_USER_DATA_DELETE);
    }

    public static String userDeleteKey(String userId) {
        return "user-delete:" + userId;
    }

    private int writeRuleEvent(AlertRule rule, String eventType, String op) {
        return outboxMapper.insert(buildRuleEvent(rule, eventType, op));
    }

    private OutboxEvent buildRuleEvent(AlertRule rule, String eventType, String op) {
        ObjectNode payload = objectMapper.createObjectNode()
                .put("ruleId", rule.getId())
                .put("version", rule.getVersion())
                .put("op", op)
                .put("market", rule.getMarket())
                .put("symbol", rule.getSymbol())
                .put("ruleType", rule.getRuleType())
                .put("condition", rule.getCondition())
                .put("cooldownSec", rule.getCooldownSec());
        if (rule.getEndpointIdsJson() != null) {
            payload.put("endpointIdsJson", rule.getEndpointIdsJson());
        }
        OutboxEvent event = new OutboxEvent();
        event.setAggregateType(AGGREGATE_RULE);
        event.setAggregateId(rule.getId());
        event.setEventType(eventType);
        event.setEventKey("rule:" + rule.getId() + ":v" + rule.getVersion());
        event.setPayload(payload.toString());
        return event;
    }
}
