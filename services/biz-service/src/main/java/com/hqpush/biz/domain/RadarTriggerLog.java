package com.hqpush.biz.domain;

import java.util.Date;

/**
 * 策略雷达触发与 Hook 投递日志实体（对应 {@code radar_trigger_log} 表）。
 */
public class RadarTriggerLog {

    private String id;
    private String radarId;
    private String userId;
    private String eventType;
    private String symbolsJson;
    private int hitCount;
    private String channel;
    private String endpointId;
    private String endpointName;
    private boolean delivered;
    private Integer statusCode;
    private Long latencyMs;
    private String errorMsg;
    private Date triggeredAt;

    public String getId() { return id; }
    public void setId(String id) { this.id = id; }
    public String getRadarId() { return radarId; }
    public void setRadarId(String radarId) { this.radarId = radarId; }
    public String getUserId() { return userId; }
    public void setUserId(String userId) { this.userId = userId; }
    public String getEventType() { return eventType; }
    public void setEventType(String eventType) { this.eventType = eventType; }
    public String getSymbolsJson() { return symbolsJson; }
    public void setSymbolsJson(String symbolsJson) { this.symbolsJson = symbolsJson; }
    public int getHitCount() { return hitCount; }
    public void setHitCount(int hitCount) { this.hitCount = hitCount; }
    public String getChannel() { return channel; }
    public void setChannel(String channel) { this.channel = channel; }
    public String getEndpointId() { return endpointId; }
    public void setEndpointId(String endpointId) { this.endpointId = endpointId; }
    public String getEndpointName() { return endpointName; }
    public void setEndpointName(String endpointName) { this.endpointName = endpointName; }
    public boolean isDelivered() { return delivered; }
    public void setDelivered(boolean delivered) { this.delivered = delivered; }
    public Integer getStatusCode() { return statusCode; }
    public void setStatusCode(Integer statusCode) { this.statusCode = statusCode; }
    public Long getLatencyMs() { return latencyMs; }
    public void setLatencyMs(Long latencyMs) { this.latencyMs = latencyMs; }
    public String getErrorMsg() { return errorMsg; }
    public void setErrorMsg(String errorMsg) { this.errorMsg = errorMsg; }
    public Date getTriggeredAt() { return triggeredAt; }
    public void setTriggeredAt(Date triggeredAt) { this.triggeredAt = triggeredAt; }
}
