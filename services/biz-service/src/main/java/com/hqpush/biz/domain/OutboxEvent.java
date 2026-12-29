package com.hqpush.biz.domain;

/**
 * 事务发件箱事件实体（对应 {@code outbox_event} 表，用于可靠桥接业务事务与下游消费）。
 */
public class OutboxEvent {

    private String id;
    private String aggregateType;
    private String aggregateId;
    private String eventType;
    private String eventKey;
    private String payload;

    public String getId() { return id; }
    public void setId(String id) { this.id = id; }
    public String getAggregateType() { return aggregateType; }
    public void setAggregateType(String aggregateType) { this.aggregateType = aggregateType; }
    public String getAggregateId() { return aggregateId; }
    public void setAggregateId(String aggregateId) { this.aggregateId = aggregateId; }
    public String getEventType() { return eventType; }
    public void setEventType(String eventType) { this.eventType = eventType; }
    public String getEventKey() { return eventKey; }
    public void setEventKey(String eventKey) { this.eventKey = eventKey; }
    public String getPayload() { return payload; }
    public void setPayload(String payload) { this.payload = payload; }
}
