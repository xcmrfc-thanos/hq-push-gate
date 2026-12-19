package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.PrivacyService;
import org.springframework.web.bind.annotation.*;

import java.util.Map;

/**
 * 用户自助隐私接口（需 Bearer JWT；docs/13 §四 合规与隐私）：
 * - GET /api/v1/me/export：导出个人业务数据（不含口令哈希/明文密钥）
 * - DELETE /api/v1/me/account（及 POST /api/v1/me/account/delete）：注销并删除 biz 表数据、吊销令牌
 */
@RestController
@RequestMapping("/api/v1/me")
public class MeController {

    private final PrivacyService privacy;
    private final AuthController authHelper;

    public MeController(PrivacyService privacy, AuthController authHelper) {
        this.privacy = privacy;
        this.authHelper = authHelper;
    }

    @GetMapping("/export")
    public Map<String, Object> export(@RequestHeader("Authorization") String authorization) {
        String uid = authHelper.currentUid(authorization);
        return ApiResult.ok(privacy.exportUserData(uid));
    }

    @DeleteMapping("/account")
    public Map<String, Object> deleteAccount(@RequestHeader("Authorization") String authorization) {
        String uid = authHelper.currentUid(authorization);
        Map<String, Integer> deleted = privacy.deleteAccount(uid);
        return ApiResult.ok(Map.of("deleted", true, "deleted_rows", deleted));
    }

    @PostMapping("/account/delete")
    public Map<String, Object> deleteAccountPost(@RequestHeader("Authorization") String authorization) {
        return deleteAccount(authorization);
    }
}
