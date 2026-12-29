package com.hqpush.biz.interfaces.dto;

/**
 * 开放平台开发者接入配置接口 DTO 集合（Java 21 Record）。
 */
public final class DeveloperDtos {

    private DeveloperDtos() {
    }

    public record CreateDeveloperRequest(String pushMode) {
    }

    public record UpdatePushModeRequest(String pushMode) {
    }
}
