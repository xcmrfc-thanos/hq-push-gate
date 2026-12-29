package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.PrivacyService;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.infrastructure.redis.RateLimiter;
import com.hqpush.biz.interfaces.dto.ApiResult;
import com.hqpush.biz.interfaces.dto.AuthDtos;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

import java.util.Map;

/**
 * 用户隐私与账号自助治理接口（{@code GET /api/v1/me/export} 与 {@code DELETE /api/v1/me/account}）。
 */
@RestController
@RequestMapping("/api/v1/me")
public class MeController {

    private final PrivacyService privacy;
    private final RateLimiter rateLimiter;

    public MeController(PrivacyService privacy, RateLimiter rateLimiter) {
        this.privacy = privacy;
        this.rateLimiter = rateLimiter;
    }

    @GetMapping("/export")
    public Map<String, Object> export(@CurrentUserId String uid) {
        rateLimiter.checkAccountAction(uid);
        return ApiResult.ok(privacy.exportUserData(uid));
    }

    @DeleteMapping("/account")
    public Map<String, Object> deleteAccount(@CurrentUserId String uid,
                                             @RequestBody(required = false) AuthDtos.DeleteAccountRequest body) {
        rateLimiter.checkAccountAction(uid);
        String password = body == null ? null : body.password();
        Map<String, Object> deleted = privacy.deleteAccount(uid, password);
        return ApiResult.ok(Map.of("deleted", true, "deleted_rows", deleted));
    }
}
