package com.hqpush.biz.domain;

import java.util.Date;

/** 多端点 Hook 配置实体（user_webhook_endpoint，V13；docs/14 P3-1）。 */
public class WebhookEndpoint {

    private String id;
    private String userId;
    private String name;
    private String endpointType; // webhook|feishu|dd|wecom
    private String url;
    private String secret;       // SecretBox v1 密文
    private String templateBody;
    private int tradingHoursOnly;
    // V6：静默时段 / 聚合窗口 / 健康度（OK 默认值兼容未迁移库读取）
    private String quietHoursJson;
    private int batchWindowSec;
    private String healthStatus;
    private int consecutiveFailures;
    private Date lastErrorAt;
    private int enabled;
    private Date createdAt;
    private Date updatedAt;

    public String getId() { return id; }
    public void setId(String id) { this.id = id; }
    public String getUserId() { return userId; }
    public void setUserId(String userId) { this.userId = userId; }
    public String getName() { return name; }
    public void setName(String name) { this.name = name; }
    public String getEndpointType() { return endpointType; }
    public void setEndpointType(String endpointType) { this.endpointType = endpointType; }
    public String getUrl() { return url; }
    public void setUrl(String url) { this.url = url; }
    public String getSecret() { return secret; }
    public void setSecret(String secret) { this.secret = secret; }
    public String getTemplateBody() { return templateBody; }
    public void setTemplateBody(String templateBody) { this.templateBody = templateBody; }
    public int getTradingHoursOnly() { return tradingHoursOnly; }
    public void setTradingHoursOnly(int tradingHoursOnly) { this.tradingHoursOnly = tradingHoursOnly; }
    public String getQuietHoursJson() { return quietHoursJson; }
    public void setQuietHoursJson(String quietHoursJson) { this.quietHoursJson = quietHoursJson; }
    public int getBatchWindowSec() { return batchWindowSec; }
    public void setBatchWindowSec(int batchWindowSec) { this.batchWindowSec = batchWindowSec; }
    public String getHealthStatus() { return healthStatus; }
    public void setHealthStatus(String healthStatus) { this.healthStatus = healthStatus; }
    public int getConsecutiveFailures() { return consecutiveFailures; }
    public void setConsecutiveFailures(int consecutiveFailures) { this.consecutiveFailures = consecutiveFailures; }
    public Date getLastErrorAt() { return lastErrorAt; }
    public void setLastErrorAt(Date lastErrorAt) { this.lastErrorAt = lastErrorAt; }
    public int getEnabled() { return enabled; }
    public void setEnabled(int enabled) { this.enabled = enabled; }
    public Date getCreatedAt() { return createdAt; }
    public void setCreatedAt(Date createdAt) { this.createdAt = createdAt; }
    public Date getUpdatedAt() { return updatedAt; }
    public void setUpdatedAt(Date updatedAt) { this.updatedAt = updatedAt; }
}
