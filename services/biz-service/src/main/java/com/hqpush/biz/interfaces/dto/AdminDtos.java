package com.hqpush.biz.interfaces.dto;

/**
 * 运维管理与压测控制接口请求 DTO 集合（Java 21 Record）。
 */
public final class AdminDtos {

    private AdminDtos() {
    }

    public record TickSourceRequest(Double rate) {
    }

    public record BenchUsersRequest(Integer count) {
    }

    public record BenchRulesRequest(String userId, Integer count) {
    }

    public record GrantPlanRequest(String userId, String planType, Object expireTime) {
    }
}
