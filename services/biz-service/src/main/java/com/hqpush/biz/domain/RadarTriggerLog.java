package com.hqpush.biz.domain;

import java.util.Date;

/** 策略雷达触发与 Hook 投递日志（radar_trigger_log，V12；docs/14 P2-3）。 */
public class RadarTriggerLog {

    private long id;
    private long radarId;
    private long userId;
    private String eventType;
    private String symbolsJson;
    private int hitCount;
    private String channel;
    private Long endpointId;
    private String endpointName;
    private int delivered;
    private Integer statusCode;
    private Long latencyMs;
    private String errorMsg;
    private Date triggeredAt;

    public long getId() { return id; }
    public void setId(long id) { this.id = id; }
    public long getRadarId() { return radarId; }
    public void setRadarId(long radarId) { this.radarId = radarId; }
    public long getUserId() { return userId; }
    public void setUserId(long userId) { this.userId = userId; }
    public String getEventType() { return eventType; }
    public void setEventType(String eventType) { this.eventType = eventType; }
    public String getSymbolsJson() { return symbolsJson; }
    public void setSymbolsJson(String symbolsJson) { this.symbolsJson = symbolsJson; }
    public int getHitCount() { return hitCount; }
    public void setHitCount(int hitCount) { this.hitCount = hitCount; }
    public String getChannel() { return channel; }
    public void setChannel(String channel) { this.channel = channel; }
    public Long getEndpointId() { return endpointId; }
    public void setEndpointId(Long endpointId) { this.endpointId = endpointId; }
    public String getEndpointName() { return endpointName; }
    public void setEndpointName(String endpointName) { this.endpointName = endpointName; }
    public int getDelivered() { return delivered; }
    public void setDelivered(int delivered) { this.delivered = delivered; }
    public Integer getStatusCode() { return statusCode; }
    public void setStatusCode(Integer statusCode) { this.statusCode = statusCode; }
    public Long getLatencyMs() { return latencyMs; }
    public void setLatencyMs(Long latencyMs) { this.latencyMs = latencyMs; }
    public String getErrorMsg() { return errorMsg; }
    public void setErrorMsg(String errorMsg) { this.errorMsg = errorMsg; }
    public Date getTriggeredAt() { return triggeredAt; }
    public void setTriggeredAt(Date triggeredAt) { this.triggeredAt = triggeredAt; }
}
