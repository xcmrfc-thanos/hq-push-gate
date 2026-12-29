package com.hqpush.biz.domain;

import java.util.Date;

/**
 * 策略雷达实体（对应 {@code strategy_radar} 表，承载动态选股池 Hook 与调度状态）。
 */
public class StrategyRadar {

    private String id;
    private String userId;
    private String name;
    private String market;
    private String conditionJson;
    private String filtersJson;
    private String sortBy;
    private int intervalSec;
    private String channelPrefer;
    private String endpointIdsJson;
    private boolean tradingHoursOnly;
    private int cooldownSec;
    private int status;
    private Date lastRunAt;
    private Date nextRunAt;
    private int lastHitCount;
    private String lastHitsJson;
    private Date createdAt;
    private Date updatedAt;

    public String getId() { return id; }
    public void setId(String id) { this.id = id; }
    public String getUserId() { return userId; }
    public void setUserId(String userId) { this.userId = userId; }
    public String getName() { return name; }
    public void setName(String name) { this.name = name; }
    public String getMarket() { return market; }
    public void setMarket(String market) { this.market = market; }
    public String getConditionJson() { return conditionJson; }
    public void setConditionJson(String conditionJson) { this.conditionJson = conditionJson; }
    public String getFiltersJson() { return filtersJson; }
    public void setFiltersJson(String filtersJson) { this.filtersJson = filtersJson; }
    public String getSortBy() { return sortBy; }
    public void setSortBy(String sortBy) { this.sortBy = sortBy; }
    public int getIntervalSec() { return intervalSec; }
    public void setIntervalSec(int intervalSec) { this.intervalSec = intervalSec; }
    public String getChannelPrefer() { return channelPrefer; }
    public void setChannelPrefer(String channelPrefer) { this.channelPrefer = channelPrefer; }
    public String getEndpointIdsJson() { return endpointIdsJson; }
    public void setEndpointIdsJson(String endpointIdsJson) { this.endpointIdsJson = endpointIdsJson; }
    public boolean isTradingHoursOnly() { return tradingHoursOnly; }
    public void setTradingHoursOnly(boolean tradingHoursOnly) { this.tradingHoursOnly = tradingHoursOnly; }
    public int getCooldownSec() { return cooldownSec; }
    public void setCooldownSec(int cooldownSec) { this.cooldownSec = cooldownSec; }
    public int getStatus() { return status; }
    public void setStatus(int status) { this.status = status; }
    public Date getLastRunAt() { return lastRunAt; }
    public void setLastRunAt(Date lastRunAt) { this.lastRunAt = lastRunAt; }
    public Date getNextRunAt() { return nextRunAt; }
    public void setNextRunAt(Date nextRunAt) { this.nextRunAt = nextRunAt; }
    public int getLastHitCount() { return lastHitCount; }
    public void setLastHitCount(int lastHitCount) { this.lastHitCount = lastHitCount; }
    public String getLastHitsJson() { return lastHitsJson; }
    public void setLastHitsJson(String lastHitsJson) { this.lastHitsJson = lastHitsJson; }
    public Date getCreatedAt() { return createdAt; }
    public void setCreatedAt(Date createdAt) { this.createdAt = createdAt; }
    public Date getUpdatedAt() { return updatedAt; }
    public void setUpdatedAt(Date updatedAt) { this.updatedAt = updatedAt; }
}
