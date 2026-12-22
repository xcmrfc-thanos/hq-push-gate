package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AlertProxyService;
import com.hqpush.biz.application.DeveloperService;
import com.hqpush.biz.application.ApiResult;

import com.hqpush.biz.domain.DeveloperConfig;
import org.springframework.web.bind.annotation.*;

import java.util.Map;

/** 开发者接入配置（/api/v1/developer，JWT 用户面；docs/10 §7 契约 / docs/12 B18 / docs/14 P1-4）。
 *  app_secret 明文仅在创建/轮换响应出现一次，其余查询一律脱敏。 */
@RestController
@RequestMapping("/api/v1/developer")
public class DeveloperController {

    private final DeveloperService devs;
    private final AuthController authHelper;
    private final AlertProxyService alertProxy;

    public DeveloperController(DeveloperService devs, AuthController authHelper, AlertProxyService alertProxy) {
        this.devs = devs;
        this.authHelper = authHelper;
        this.alertProxy = alertProxy;
    }

    @GetMapping("/config")
    public Map<String, Object> get(@RequestHeader("Authorization") String authorization) {
        String uid = authHelper.currentUid(authorization);
        DeveloperConfig c = devs.getByUser(uid);
        if (c == null) {
            return ApiResult.err(40401, "developer config not found (POST to create)");
        }
        boolean hasSecret = c.getAppSecret() != null && !c.getAppSecret().isBlank();
        return ApiResult.ok(Map.of(
                "access_key", c.getAccessKey(),
                "app_secret", hasSecret ? "********" : "",
                "has_secret", hasSecret,
                "push_mode", c.getPushMode(),
                "hook_url", c.getHookUrl() == null ? "" : c.getHookUrl()));
    }

    @PostMapping("/config")
    public Map<String, Object> create(@RequestHeader("Authorization") String authorization,
                                      @RequestBody(required = false) Map<String, String> body) {
        String uid = authHelper.currentUid(authorization);
        body = body == null ? Map.of() : body;
        var issued = devs.create(uid, body.get("pushMode"), body.get("hookUrl"));
        return ApiResult.ok(Map.of(
                "access_key", issued.cfg().getAccessKey(),
                "app_secret", issued.plainSecret(), // 仅此一次下发
                "push_mode", issued.cfg().getPushMode()));
    }

    @PostMapping("/config/rotate")
    public Map<String, Object> rotate(@RequestHeader("Authorization") String authorization) {
        String uid = authHelper.currentUid(authorization);
        var issued = devs.rotate(uid);
        return ApiResult.ok(Map.of(
                "access_key", issued.cfg().getAccessKey(),
                "app_secret", issued.plainSecret()));
    }

    @PutMapping("/config/push")
    public Map<String, Object> updatePush(@RequestHeader("Authorization") String authorization,
                                          @RequestBody Map<String, String> body) {
        String uid = authHelper.currentUid(authorization);
        devs.updatePush(uid, body.get("pushMode"), body.get("hookUrl"));
        return ApiResult.ok();
    }

    /** 一键发送带 HMAC v2 签名的 Webhook 测试事件（hook_ping），返回对端状态码与耗时。 */
    @PostMapping("/config/test")
    public Map<String, Object> testHook(@RequestHeader("Authorization") String authorization) {
        String uid = authHelper.currentUid(authorization);
        DeveloperConfig c = devs.getByUser(uid);
        if (c == null || c.getHookUrl() == null || c.getHookUrl().isBlank()) {
            return ApiResult.err(40010, "webhook hook_url not configured");
        }
        return alertProxy.testWebhook(uid);
    }
}
