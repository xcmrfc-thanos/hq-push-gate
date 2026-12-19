package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.WebhookEndpointService;
import org.springframework.web.bind.annotation.*;

import java.util.Map;

/** 多端点 Hook 管理接口（/api/v1/hooks/endpoints，JWT 用户面；docs/14 P3-1 / P3-2）。 */
@RestController
@RequestMapping("/api/v1/hooks/endpoints")
public class WebhookEndpointController {

    private final WebhookEndpointService endpoints;
    private final AuthController authHelper;

    public WebhookEndpointController(WebhookEndpointService endpoints, AuthController authHelper) {
        this.endpoints = endpoints;
        this.authHelper = authHelper;
    }

    @GetMapping
    public Map<String, Object> list(@RequestHeader("Authorization") String authorization) {
        String uid = authHelper.currentUid(authorization);
        return ApiResult.ok(endpoints.listMasked(uid));
    }

    @PostMapping
    public Map<String, Object> create(@RequestHeader("Authorization") String authorization,
                                      @RequestBody Map<String, Object> body) {
        String uid = authHelper.currentUid(authorization);
        return ApiResult.ok(endpoints.create(
                uid,
                str(body.get("name")),
                str(body.get("endpointType")),
                str(body.get("url")),
                str(body.get("secret")),
                str(body.get("templateBody")),
                Boolean.TRUE.equals(body.get("tradingHoursOnly"))));
    }

    @PutMapping("/{id}")
    public Map<String, Object> update(@RequestHeader("Authorization") String authorization,
                                      @PathVariable("id") String id,
                                      @RequestBody Map<String, Object> body) {
        String uid = authHelper.currentUid(authorization);
        int enabled = Boolean.FALSE.equals(body.get("enabled")) ? 0 : 1;
        return ApiResult.ok(endpoints.update(
                uid, id,
                str(body.get("name")),
                str(body.get("endpointType")),
                str(body.get("url")),
                str(body.get("secret")),
                str(body.get("templateBody")),
                Boolean.TRUE.equals(body.get("tradingHoursOnly")),
                enabled));
    }

    @DeleteMapping("/{id}")
    public Map<String, Object> delete(@RequestHeader("Authorization") String authorization,
                                      @PathVariable("id") String id) {
        String uid = authHelper.currentUid(authorization);
        endpoints.delete(uid, id);
        return ApiResult.ok();
    }

    @PostMapping("/{id}/test")
    public Map<String, Object> test(@RequestHeader("Authorization") String authorization,
                                    @PathVariable("id") String id) {
        String uid = authHelper.currentUid(authorization);
        return endpoints.testEndpoint(uid, id);
    }

    private static String str(Object o) {
        return o == null ? null : String.valueOf(o);
    }
}
