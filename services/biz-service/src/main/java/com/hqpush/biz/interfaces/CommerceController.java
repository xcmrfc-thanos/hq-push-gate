package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.CommerceService;
import com.hqpush.biz.application.RuleService;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.domain.UserVip;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.*;

import java.time.Instant;
import java.time.OffsetDateTime;
import java.time.format.DateTimeParseException;
import java.util.Date;
import java.util.LinkedHashMap;
import java.util.Map;

/** 商业化闭环（docs/12 B19）：管理端套餐发放 + 用户面自助绑定。
 *  /admin/commerce/* 在 APISIX 边缘 JWT 之外再验 X-Internal-Token（docs/11 §4），并写审计。 */
@RestController
public class CommerceController {

    private final CommerceService commerce;
    private final AdminGuard guard;

    @Autowired
    public CommerceController(CommerceService commerce, AdminGuard guard) {
        this.commerce = commerce;
        this.guard = guard;
    }

    /** 兼容旧单测/装配路径（@CurrentUserId 已替代 AuthController 依赖）。 */
    public CommerceController(CommerceService commerce, AdminGuard guard, AuthController ignored) {
        this(commerce, guard);
    }

    // ---- 管理端 ----

    @PostMapping("/api/v1/admin/commerce/grant")
    public Map<String, Object> grant(@RequestHeader(value = "Authorization", required = false) String authorization,
                                     @RequestHeader(value = "X-Internal-Token", required = false) String token,
                                     @RequestBody Map<String, Object> body) {
        // 鉴权：ADMIN JWT 或共享内部口令；操作人取自已认证主体，忽略请求体 operator（防伪审计）
        AdminGuard.Principal principal = guard.requireAdmin(authorization, token);
        String userId = String.valueOf(body.get("userId"));
        String plan = String.valueOf(body.get("planType"));
        Date expire = parseExpireTime(body.get("expireTime"));
        UserVip v = commerce.grant(userId, plan, expire, principal.operator());
        return ApiResult.ok(v);
    }

    /** 兼容毫秒时间戳（Number/String）与 Jackson 3 ISO-8601 字符串（Instant.parse）。 */
    static Date parseExpireTime(Object raw) {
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
            // fall through to ISO-8601
        }
        try {
            return Date.from(Instant.parse(s));
        } catch (DateTimeParseException first) {
            try {
                return Date.from(OffsetDateTime.parse(s).toInstant());
            } catch (DateTimeParseException second) {
                throw new RuleService.BadRequestException("invalid expireTime");
            }
        }
    }

    // ---- 用户面自助绑定（@CurrentUserId 由 ArgumentResolver 从 Bearer JWT 解析） ----

    @PutMapping("/api/v1/me/bindings/email")
    public Map<String, Object> bindEmail(@CurrentUserId String userId,
                                         @RequestBody Map<String, String> body) {
        commerce.bindEmail(userId, body.get("email"));
        return ApiResult.ok();
    }

    @PutMapping("/api/v1/me/bindings/phone")
    public Map<String, Object> bindPhone(@CurrentUserId String userId,
                                         @RequestBody Map<String, String> body) {
        commerce.bindPhone(userId, body.get("phone"));
        return ApiResult.ok();
    }

    @PutMapping("/api/v1/me/bindings/webhooks")
    public Map<String, Object> bindWebhooks(@CurrentUserId String userId,
                                            @RequestBody Map<String, String> body) {
        commerce.bindWebhooks(userId, body.get("dingtalk"), body.get("feishu"), body.get("channelDefault"));
        return ApiResult.ok();
    }

    @GetMapping("/api/v1/me/plan")
    public Map<String, Object> plan(@CurrentUserId String userId) {
        UserVip v = commerce.planOf(userId);
        if (v == null) {
            return ApiResult.ok(null);
        }
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("userId", v.getUserId());
        out.put("planType", v.getPlanType());
        out.put("expireTime", v.getExpireTime());
        out.put("h5MaxSub", v.getH5MaxSub());
        out.put("apiMaxSub", v.getApiMaxSub());
        out.put("allowSms", v.isAllowSms());
        out.put("channelDefault", v.getChannelDefault());
        Map<String, String> bindings = commerce.maskedWebhookBindings(userId);
        out.put("dingtalkWebhook", bindings == null ? "" : bindings.getOrDefault("dingtalkWebhook", ""));
        out.put("feishuWebhook", bindings == null ? "" : bindings.getOrDefault("feishuWebhook", ""));
        return ApiResult.ok(out);
    }
}
