package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.PrivacyService;
import com.hqpush.biz.application.RateLimiter;
import com.hqpush.biz.config.CurrentUserId;
import org.springframework.web.bind.annotation.*;

import java.util.Map;

/**
 * 用户自助隐私接口（需 Bearer JWT；docs/13 §四 合规与隐私）：
 * - GET /api/v1/me/export：导出个人业务数据（不含口令哈希/明文密钥）
 * - DELETE /api/v1/me/account（及 POST /api/v1/me/account/delete）：校验当前密码后注销并删除 biz 表数据、吊销令牌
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
                                             @RequestBody(required = false) Map<String, String> body) {
        return doDeleteAccount(uid, body);
    }

    @PostMapping("/account/delete")
    public Map<String, Object> deleteAccountPost(@CurrentUserId String uid,
                                                 @RequestBody(required = false) Map<String, String> body) {
        return doDeleteAccount(uid, body);
    }

    private Map<String, Object> doDeleteAccount(String uid, Map<String, String> body) {
        rateLimiter.checkAccountAction(uid);
        String password = null;
        if (body != null) {
            for (String k : new String[]{"password", "current_password", "currentPassword"}) {
                String v = body.get(k);
                if (v != null && !v.isBlank()) {
                    password = v;
                    break;
                }
            }
        }
        Map<String, Object> deleted = privacy.deleteAccount(uid, password);
        return ApiResult.ok(Map.of("deleted", true, "deleted_rows", deleted));
    }
}
