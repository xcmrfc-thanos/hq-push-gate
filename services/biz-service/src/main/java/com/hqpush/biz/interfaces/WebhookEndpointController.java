package com.hqpush.biz.interfaces;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.RateLimiter;
import com.hqpush.biz.application.RuleService;
import com.hqpush.biz.application.WebhookEndpointService;
import com.hqpush.biz.config.CurrentUserId;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.*;

import java.util.Map;

/** 多端点 Hook 管理接口（/api/v1/hooks/endpoints，JWT 用户面；docs/14 P3-1 / P3-2）。 */
@RestController
@RequestMapping("/api/v1/hooks/endpoints")
public class WebhookEndpointController {

    private final WebhookEndpointService endpoints;
    private final RateLimiter rateLimiter;
    private final ObjectMapper om;

    public WebhookEndpointController(WebhookEndpointService endpoints) {
        this(endpoints, null, new ObjectMapper());
    }

    public WebhookEndpointController(WebhookEndpointService endpoints, RateLimiter rateLimiter) {
        this(endpoints, rateLimiter, new ObjectMapper());
    }

    @Autowired
    public WebhookEndpointController(WebhookEndpointService endpoints, RateLimiter rateLimiter, ObjectMapper om) {
        this.endpoints = endpoints;
        this.rateLimiter = rateLimiter;
        this.om = om == null ? new ObjectMapper() : om;
    }

    @GetMapping
    public Map<String, Object> list(@CurrentUserId String userId) {
        return ApiResult.ok(endpoints.listMasked(userId));
    }

    @PostMapping
    public Map<String, Object> create(@CurrentUserId String userId,
                                      @RequestBody Map<String, Object> body) {
        return ApiResult.ok(endpoints.create(
                userId,
                str(body.get("name")),
                str(body.get("endpointType")),
                str(body.get("url")),
                str(body.get("secret")),
                str(body.get("templateBody")),
                Boolean.TRUE.equals(body.get("tradingHoursOnly")),
                quietHoursValue(body),
                asInt(body.get("batchWindowSec"))));
    }

    @PutMapping("/{id}")
    public Map<String, Object> update(@CurrentUserId String userId,
                                      @PathVariable("id") String id,
                                      @RequestBody Map<String, Object> body) {
        int enabled = Boolean.FALSE.equals(body.get("enabled")) ? 0 : 1;
        boolean clearSecret = Boolean.TRUE.equals(body.get("clearSecret"));
        boolean quietProvided = body.containsKey("quietHoursJson") || body.containsKey("quietHours");
        boolean batchProvided = body.containsKey("batchWindowSec");
        if (!quietProvided && !batchProvided) {
            return ApiResult.ok(endpoints.update(
                    userId, id,
                    str(body.get("name")),
                    str(body.get("endpointType")),
                    str(body.get("url")),
                    str(body.get("secret")),
                    str(body.get("templateBody")),
                    Boolean.TRUE.equals(body.get("tradingHoursOnly")),
                    enabled,
                    clearSecret));
        }
        return ApiResult.ok(endpoints.update(
                userId, id,
                str(body.get("name")),
                str(body.get("endpointType")),
                str(body.get("url")),
                str(body.get("secret")),
                str(body.get("templateBody")),
                Boolean.TRUE.equals(body.get("tradingHoursOnly")),
                enabled,
                clearSecret,
                quietHoursValue(body),
                asInt(body.get("batchWindowSec")),
                quietProvided,
                batchProvided));
    }

    /** 模板实时预览：内置模拟行情纯内存渲染，无外网请求。 */
    @PostMapping("/preview-template")
    public Map<String, Object> previewTemplate(@CurrentUserId String userId,
                                               @RequestBody Map<String, Object> body) {
        return ApiResult.ok(endpoints.previewTemplate(
                str(body.get("endpointType")),
                str(body.get("templateBody"))));
    }

    @DeleteMapping("/{id}")
    public Map<String, Object> delete(@CurrentUserId String userId,
                                      @PathVariable("id") String id) {
        endpoints.delete(userId, id);
        return ApiResult.ok();
    }

    /** 一键连通性测试：按账号动作限流，4xx/5xx 返回真实 HTTP 状态码。 */
    @PostMapping("/{id}/test")
    public ResponseEntity<Map<String, Object>> test(@CurrentUserId String userId,
                                                    @PathVariable("id") String id) {
        if (rateLimiter != null) {
            rateLimiter.checkAccountAction(userId);
        }
        Map<String, Object> result = endpoints.testEndpoint(userId, id);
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

    private static String str(Object o) {
        return o == null ? null : String.valueOf(o);
    }

    private static String quietHoursValue(Map<String, Object> body) {
        Object raw = body.containsKey("quietHoursJson") ? body.get("quietHoursJson") : body.get("quietHours");
        if (raw == null) {
            return null;
        }
        if (raw instanceof String s) {
            return s;
        }
        try {
            return new ObjectMapper().writeValueAsString(raw);
        } catch (Exception e) {
            throw new RuleService.BadRequestException("quietHoursJson is not valid JSON");
        }
    }

    private static Integer asInt(Object o) {
        if (o instanceof Number n) {
            return n.intValue();
        }
        if (o instanceof String s && !s.isBlank()) {
            try {
                return Integer.parseInt(s.trim());
            } catch (NumberFormatException ignored) {
                return null;
            }
        }
        return null;
    }
}
