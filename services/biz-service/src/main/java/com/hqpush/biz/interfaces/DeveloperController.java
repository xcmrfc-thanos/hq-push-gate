package com.hqpush.biz.interfaces;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.AlertProxyService;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.DeveloperService;
import com.hqpush.biz.application.RateLimiter;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.domain.DeveloperConfig;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.*;

import java.util.Map;

/** 开发者接入配置（/api/v1/developer，JWT 用户面；docs/10 §7 契约 / docs/12 B18 / docs/14 P1-4）。
 *  app_secret 明文仅在创建/轮换响应出现一次，其余查询一律脱敏。 */
@RestController
@RequestMapping("/api/v1/developer")
public class DeveloperController {

    private final DeveloperService devs;
    private final AlertProxyService alertProxy;
    private final RateLimiter rateLimiter;
    private final ObjectMapper om;

    public DeveloperController(DeveloperService devs, AlertProxyService alertProxy, RateLimiter rateLimiter) {
        this(devs, alertProxy, rateLimiter, new ObjectMapper());
    }

    public DeveloperController(DeveloperService devs, AlertProxyService alertProxy) {
        this(devs, alertProxy, null, new ObjectMapper());
    }

    @Autowired
    public DeveloperController(DeveloperService devs, AlertProxyService alertProxy,
                               RateLimiter rateLimiter, ObjectMapper om) {
        this.devs = devs;
        this.alertProxy = alertProxy;
        this.rateLimiter = rateLimiter;
        this.om = om == null ? new ObjectMapper() : om;
    }

    @GetMapping("/config")
    public Map<String, Object> get(@CurrentUserId String userId) {
        DeveloperConfig c = devs.getByUser(userId);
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
    public Map<String, Object> create(@CurrentUserId String userId,
                                      @RequestBody(required = false) Map<String, String> body) {
        body = body == null ? Map.of() : body;
        var issued = devs.create(userId, body.get("pushMode"), body.get("hookUrl"));
        return ApiResult.ok(Map.of(
                "access_key", issued.cfg().getAccessKey(),
                "app_secret", issued.plainSecret(), // 仅此一次下发
                "push_mode", issued.cfg().getPushMode()));
    }

    @PostMapping("/config/rotate")
    public Map<String, Object> rotate(@CurrentUserId String userId) {
        var issued = devs.rotate(userId);
        return ApiResult.ok(Map.of(
                "access_key", issued.cfg().getAccessKey(),
                "app_secret", issued.plainSecret()));
    }

    @PutMapping("/config/push")
    public Map<String, Object> updatePush(@CurrentUserId String userId,
                                          @RequestBody Map<String, String> body) {
        devs.updatePush(userId, body.get("pushMode"), body.get("hookUrl"));
        return ApiResult.ok();
    }

    /** 一键发送带 HMAC v2 签名的 Webhook 测试事件（hook_ping），返回对端状态码与耗时；错误返回真实 HTTP 状态。 */
    @PostMapping("/config/test")
    public ResponseEntity<Map<String, Object>> testHook(@CurrentUserId String userId) {
        if (rateLimiter != null) {
            rateLimiter.checkAccountAction(userId);
        }
        DeveloperConfig c = devs.getByUser(userId);
        if (c == null || c.getHookUrl() == null || c.getHookUrl().isBlank()) {
            return ResponseEntity.status(HttpStatus.BAD_REQUEST)
                    .body(ApiResult.err(40010, "webhook hook_url not configured"));
        }
        Map<String, Object> result = alertProxy.testWebhook(userId);
        return ResponseEntity.status(statusOf(result)).body(result);
    }

    private static HttpStatus statusOf(Map<String, Object> result) {
        Object codeObj = result == null ? null : result.get("code");
        int code = codeObj instanceof Number n ? n.intValue() : 0;
        if (code == 0) {
            return HttpStatus.OK;
        }
        if (code == 40010) {
            return HttpStatus.BAD_REQUEST;
        }
        if (code == 50313) {
            return HttpStatus.SERVICE_UNAVAILABLE;
        }
        if (code >= 50000) {
            return HttpStatus.BAD_GATEWAY;
        }
        if (code >= 40000) {
            return HttpStatus.BAD_REQUEST;
        }
        return HttpStatus.OK;
    }
}
