package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.exception.UnauthorizedException;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.infrastructure.persistence.UserVipMapper;
import com.hqpush.biz.infrastructure.security.InternalTokenService;
import com.hqpush.biz.interfaces.dto.ApiResult;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestHeader;
import org.springframework.web.bind.annotation.RestController;

import java.util.LinkedHashMap;
import java.util.Map;

/**
 * 内部权益回源接口（供 ws-gateway 在 Redis 缓存未命中时按 {@code X-Internal-Token} 回源查询）。
 */
@RestController
public class InternalEntitlementController {

    private final InternalTokenService internalTokens;
    private final UserVipMapper userVips;

    public InternalEntitlementController(InternalTokenService internalTokens, UserVipMapper userVips) {
        this.internalTokens = internalTokens;
        this.userVips = userVips;
    }

    @GetMapping("/internal/v1/entitlement/{uid}")
    public Map<String, Object> entitlement(
            @RequestHeader(value = "X-Internal-Token", required = false) String token,
            @PathVariable("uid") String uid) {
        if (!internalTokens.matches(token)) {
            throw new UnauthorizedException(40103, "invalid internal token");
        }
        UserVip vip = userVips.findByUserId(uid);
        String planType = (vip == null || vip.getPlanType() == null || vip.getPlanType().isBlank())
                ? "free" : vip.getPlanType().trim();
        Long expireTime = (vip == null || vip.getExpireTime() == null)
                ? null : vip.getExpireTime().getTime();
        Map<String, Object> data = new LinkedHashMap<>();
        data.put("plan_type", planType);
        data.put("expire_time", expireTime);
        return ApiResult.ok(data);
    }
}
