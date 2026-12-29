package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.CommerceService;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.interfaces.dto.AdminDtos;
import com.hqpush.biz.interfaces.dto.ApiResult;
import com.hqpush.biz.interfaces.dto.CommerceDtos;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestHeader;
import org.springframework.web.bind.annotation.RestController;

import java.time.Instant;
import java.time.OffsetDateTime;
import java.time.format.DateTimeParseException;
import java.util.Date;
import java.util.Map;

/**
 * 商业化套餐发放与用户联系方式自助绑定接口（Webhook 多端点配置已收口至 {@code /api/v1/hooks/endpoints}）。
 */
@RestController
public class CommerceController {

    private final CommerceService commerce;
    private final AdminGuard guard;

    public CommerceController(CommerceService commerce, AdminGuard guard) {
        this.commerce = commerce;
        this.guard = guard;
    }

    @PostMapping("/api/v1/admin/commerce/grant")
    public Map<String, Object> grant(@RequestHeader(value = "Authorization", required = false) String authorization,
                                     @RequestHeader(value = "X-Internal-Token", required = false) String token,
                                     @RequestBody AdminDtos.GrantPlanRequest body) {
        AdminGuard.Principal principal = guard.requireAdmin(authorization, token);
        if (body == null || body.userId() == null || body.userId().isBlank()) {
            throw new BadRequestException("userId required");
        }
        Date expire = parseExpireTime(body.expireTime());
        UserVip v = commerce.grant(body.userId(), body.planType(), expire, principal.operator());
        return ApiResult.ok(v);
    }

    public static Date parseExpireTime(Object raw) {
        if (raw == null) {
            return null;
        }
        if (raw instanceof Date d) {
            return d;
        }
        if (raw instanceof Number n) {
            return new Date(n.longValue());
        }
        if (raw instanceof Instant i) {
            return Date.from(i);
        }
        if (raw instanceof OffsetDateTime odt) {
            return Date.from(odt.toInstant());
        }
        String s = String.valueOf(raw).trim();
        if (s.isEmpty()) {
            return null;
        }
        try {
            return new Date(Long.parseLong(s));
        } catch (NumberFormatException ignored) {
            // 继续尝试 ISO-8601 解析
        }
        try {
            return Date.from(Instant.parse(s));
        } catch (DateTimeParseException first) {
            try {
                return Date.from(OffsetDateTime.parse(s).toInstant());
            } catch (DateTimeParseException second) {
                throw new BadRequestException("invalid expireTime");
            }
        }
    }

    @PutMapping("/api/v1/me/bindings/email")
    public Map<String, Object> bindEmail(@CurrentUserId String userId,
                                         @RequestBody CommerceDtos.BindEmailRequest body) {
        commerce.bindEmail(userId, body == null ? null : body.email());
        return ApiResult.ok();
    }

    @PutMapping("/api/v1/me/bindings/phone")
    public Map<String, Object> bindPhone(@CurrentUserId String userId,
                                         @RequestBody CommerceDtos.BindPhoneRequest body) {
        commerce.bindPhone(userId, body == null ? null : body.phone());
        return ApiResult.ok();
    }

    @GetMapping("/api/v1/me/plan")
    public Map<String, Object> plan(@CurrentUserId String userId) {
        UserVip v = commerce.planOf(userId);
        if (v == null) {
            return ApiResult.ok(null);
        }
        return ApiResult.ok(new CommerceDtos.PlanResponse(
                v.getUserId(),
                v.getPlanType(),
                v.getExpireTime(),
                v.getH5MaxSub(),
                v.getApiMaxSub(),
                v.isAllowSms(),
                v.getChannelDefault()));
    }
}
