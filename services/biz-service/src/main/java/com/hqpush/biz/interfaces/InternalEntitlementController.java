package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.InternalTokenService;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.UserVipMapper;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestHeader;
import org.springframework.web.bind.annotation.RestController;

import java.util.LinkedHashMap;
import java.util.Map;

/**
 * 内部权益回源（ws-gateway Redis 权益缓存未命中/被驱逐时回源 biz-service）。
 * 鉴权：X-Internal-Token（恒时比较，兼容轮换期旧令牌，不出公网）。
 * 冻结契约：{"code":0,"msg":"ok","data":{"plan_type":"vip1","expire_time":1790000000000}}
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
            throw new AdminGuard.UnauthorizedException(40103, "invalid internal token");
        }
        UserVip vip = userVips.findByUserId(uid);
        String planType = vip == null || vip.getPlanType() == null || vip.getPlanType().isBlank()
                ? "free" : vip.getPlanType().trim();
        Long expireTime = vip == null || vip.getExpireTime() == null
                ? null : vip.getExpireTime().getTime();
        Map<String, Object> data = new LinkedHashMap<>();
        data.put("plan_type", planType);
        data.put("expire_time", expireTime);
        return ApiResult.ok(data);
    }
}
