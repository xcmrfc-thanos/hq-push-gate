package com.hqpush.biz.domain;

/**
 * 开发者开放平台接入配置实体（对应 {@code api_developer_config} 表）。
 *
 * <p>{@code appSecret} 仅存储 AES-256-GCM {@code v1:} 密文；Webhook 多端点配置已收口至
 * {@link WebhookEndpoint}。</p>
 */
public class DeveloperConfig {

    private String userId;
    private String accessKey;
    private String appSecret;
    private String pushMode = "ws";
    private boolean pushSubscribeChanged;

    public String getUserId() { return userId; }
    public void setUserId(String userId) { this.userId = userId; }
    public String getAccessKey() { return accessKey; }
    public void setAccessKey(String accessKey) { this.accessKey = accessKey; }
    public String getAppSecret() { return appSecret; }
    public void setAppSecret(String appSecret) { this.appSecret = appSecret; }
    public String getPushMode() { return pushMode; }
    public void setPushMode(String pushMode) { this.pushMode = pushMode; }
    public boolean isPushSubscribeChanged() { return pushSubscribeChanged; }
    public void setPushSubscribeChanged(boolean pushSubscribeChanged) {
        this.pushSubscribeChanged = pushSubscribeChanged;
    }
}
