package com.hqpush.biz.domain;

import com.fasterxml.jackson.annotation.JsonIgnore;

import java.util.List;

/**
 * 预警规则实体（对应 PostgreSQL {@code alert_rule} 表）。
 *
 * <p>HTTP JSON 仅暴露规范字段 {@code endpointIds}；数据库 JSONB 字符串字段 {@code endpointIdsJson}
 * 通过 {@link JsonIgnore} 隐藏，由应用层负责双向规范化。</p>
 */
public class AlertRule {

    private String id;
    private String userId;
    private String market;
    private String symbol;
    private String ruleType;
    private String condition;
    private int cooldownSec;
    private int status;
    private long version;
    private String channelPrefer;
    private String source;
    private String subscribeKey;
    @JsonIgnore
    private String endpointIdsJson;
    private List<String> endpointIds;

    public String getId() { return id; }
    public void setId(String id) { this.id = id; }
    public String getUserId() { return userId; }
    public void setUserId(String userId) { this.userId = userId; }
    public String getMarket() { return market; }
    public void setMarket(String market) { this.market = market; }
    public String getSymbol() { return symbol; }
    public void setSymbol(String symbol) { this.symbol = symbol; }
    public String getRuleType() { return ruleType; }
    public void setRuleType(String ruleType) { this.ruleType = ruleType; }
    public String getCondition() { return condition; }
    public void setCondition(String condition) { this.condition = condition; }
    public int getCooldownSec() { return cooldownSec; }
    public void setCooldownSec(int cooldownSec) { this.cooldownSec = cooldownSec; }
    public int getStatus() { return status; }
    public void setStatus(int status) { this.status = status; }
    public long getVersion() { return version; }
    public void setVersion(long version) { this.version = version; }
    public String getChannelPrefer() { return channelPrefer; }
    public void setChannelPrefer(String channelPrefer) { this.channelPrefer = channelPrefer; }
    public String getSource() { return source; }
    public void setSource(String source) { this.source = source; }
    public String getSubscribeKey() { return subscribeKey; }
    public void setSubscribeKey(String subscribeKey) { this.subscribeKey = subscribeKey; }

    @JsonIgnore
    public String getEndpointIdsJson() { return endpointIdsJson; }

    @JsonIgnore
    public void setEndpointIdsJson(String endpointIdsJson) { this.endpointIdsJson = endpointIdsJson; }

    public List<String> getEndpointIds() { return endpointIds; }
    public void setEndpointIds(List<String> endpointIds) { this.endpointIds = endpointIds; }
}
