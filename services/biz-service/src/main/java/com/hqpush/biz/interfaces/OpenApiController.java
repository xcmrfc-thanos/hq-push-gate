package com.hqpush.biz.interfaces;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.OpenApiException;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.OpenApiVerifier;
import com.hqpush.biz.application.RuleService;
import com.hqpush.biz.application.SubscribeService;
import com.hqpush.biz.domain.AlertRuleMapper;
import com.hqpush.biz.domain.DeveloperConfig;
import jakarta.servlet.http.HttpServletRequest;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.*;

import java.security.SecureRandom;
import java.time.Duration;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;

/** 开放面（/open/v1，AK/SK 签名鉴权，docs/11 §5；Branch 18）。
 *  ① ws-ticket：60s 一次性票据换 WS 连接（避免 AK 进 URL/日志）
 *  ② developer/config：开发者自助查询（脱敏）
 *  ③ alarm/subscriptions：API 订阅列表
 *  所有请求走 verify（ts/nonce/sign）+ usage 计量 + per-AK 限流。 */
@RestController
@RequestMapping("/open/v1")
public class OpenApiController {

    private static final SecureRandom RNG = new SecureRandom();

    private final OpenApiVerifier verifier;
    private final AlertRuleMapper alertRules;
    private final SubscribeService subscribeService;
    private final org.springframework.data.redis.core.StringRedisTemplate redis;
    private final ObjectMapper om;

    public OpenApiController(OpenApiVerifier verifier, AlertRuleMapper alertRules,
                             SubscribeService subscribeService,
                             org.springframework.data.redis.core.StringRedisTemplate redis) {
        this(verifier, alertRules, subscribeService, redis, new ObjectMapper());
    }

    @Autowired
    public OpenApiController(OpenApiVerifier verifier, AlertRuleMapper alertRules,
                             SubscribeService subscribeService,
                             org.springframework.data.redis.core.StringRedisTemplate redis,
                             ObjectMapper om) {
        this.verifier = verifier;
        this.alertRules = alertRules;
        this.subscribeService = subscribeService;
        this.redis = redis;
        this.om = om == null ? new ObjectMapper() : om;
    }

    /** WS 一次性票据：60s 有效、用后即焚（docs/11 §5.2）。 */
    @PostMapping("/ws-ticket")
    public ResponseEntity<Map<String, Object>> wsTicket(HttpServletRequest http) {
        return wrap(http, (dev, body) -> {
            String ticket = "tk_" + HexFormat.of().formatHex(random16());
            redis.opsForValue().set("open:ws:" + ticket, String.valueOf(dev.getUserId()), Duration.ofSeconds(60));
            return Map.of("ticket", ticket, "expires_in", 60,
                    "ws", "/ws?token=<ticket>");
        });
    }

    @GetMapping("/developer/config")
    public ResponseEntity<Map<String, Object>> config(HttpServletRequest http) {
        return wrap(http, (dev, body) -> {
            boolean hasSecret = dev.getAppSecret() != null && !dev.getAppSecret().isBlank();
            return Map.of(
                    "access_key", dev.getAccessKey(),
                    "app_secret", hasSecret ? "********" : "",
                    "has_secret", hasSecret,
                    "push_mode", dev.getPushMode(),
                    "hook_url", dev.getHookUrl() == null ? "" : dev.getHookUrl());
        });
    }

    @GetMapping("/alarm/subscriptions")
    public ResponseEntity<Map<String, Object>> subscriptions(HttpServletRequest http) {
        return wrap(http, (dev, body) -> alertRules.listActiveBySource(dev.getUserId(), "api"));
    }

    /** 订阅创建（AK/SK 签名；支持结构化 ruleType+condition（含 COMPOSITE）与旧 riseThreshold/fallThreshold 糖衣）。 */
    @PostMapping("/alarm/subscribe")
    public ResponseEntity<Map<String, Object>> subscribe(HttpServletRequest http) {
        return wrap(http, (dev, body) -> {
            JsonNode req = parseJson(body);
            String stockCode = req.hasNonNull("stockCode") ? req.path("stockCode").asText() : req.path("symbol").asText();
            String prefer = req.path("channelPrefer").asText(null);
            List<String> endpointIds = parseEndpointIds(req.get("endpointIds"));
            com.hqpush.biz.domain.AlertRule rule;
            if (req.hasNonNull("ruleType") && req.hasNonNull("condition")) {
                String market = req.path("market").asText("A_SHARE");
                String condJson = req.get("condition").isTextual()
                        ? req.get("condition").asText()
                        : req.get("condition").toString();
                Integer cooldown = req.path("cooldownSec").isInt() ? req.path("cooldownSec").asInt() : null;
                rule = endpointIds == null
                        ? subscribeService.subscribeCondition(
                                dev.getUserId(), market, stockCode, req.path("ruleType").asText(), condJson, cooldown, prefer)
                        : subscribeService.subscribeCondition(
                                dev.getUserId(), market, stockCode, req.path("ruleType").asText(), condJson, cooldown, prefer, endpointIds);
            } else {
                Double rise = req.path("riseThreshold").isNumber() ? req.path("riseThreshold").asDouble() : null;
                Double fall = req.path("fallThreshold").isNumber() ? req.path("fallThreshold").asDouble() : null;
                rule = endpointIds == null
                        ? subscribeService.subscribe(dev.getUserId(), stockCode, rise, fall, prefer)
                        : subscribeService.subscribe(dev.getUserId(), stockCode, rise, fall, prefer, endpointIds);
            }
            return Map.of("subscribe_id", rule.getId(), "subscribe_key", rule.getSubscribeKey(),
                    "symbol", rule.getSymbol(), "rule_type", rule.getRuleType());
        });
    }

    /** 订阅退订（AK/SK 签名）。 */
    @DeleteMapping("/alarm/subscribe")
    public ResponseEntity<Map<String, Object>> unsubscribe(HttpServletRequest http,
            @RequestParam("subscribeKey") String subscribeKey) {
        return wrap(http, (dev, body) -> {
            subscribeService.unsubscribeByKey(dev.getUserId(), subscribeKey);
            return Map.of("unsubscribed", true);
        });
    }

    private JsonNode parseJson(String body) {
        try {
            return om.readTree(body == null ? "{}" : body);
        } catch (Exception e) {
            throw new IllegalArgumentException("invalid json body");
        }
    }

    private List<String> parseEndpointIds(JsonNode node) {
        if (node == null || node.isNull() || node.isMissingNode()) {
            return null;
        }
        try {
            return om.convertValue(node, new TypeReference<List<String>>() {});
        } catch (IllegalArgumentException e) {
            throw new SubscribeService.BadRequestException("invalid endpointIds");
        }
    }

    // ---- 公共：验签 + 计量 + 错误信封 ----

    private interface Handler {
        Object handle(DeveloperConfig dev, String body);
    }

    private static final int MAX_BODY_BYTES = 1 << 20;

    private ResponseEntity<Map<String, Object>> wrap(HttpServletRequest http, Handler h) {
        long t0 = System.nanoTime();
        String ak = http.getHeader("X-Access-Key");
        String rawBody;
        try {
            rawBody = readBody(http);
        } catch (IllegalArgumentException e) {
            record(ak, http, 400, t0);
            return ResponseEntity.status(HttpStatus.BAD_REQUEST).body(ApiResult.err(40010, e.getMessage()));
        }
        try {
            // 只读一次 body：验签与业务处理共用同一个 rawBody（修复二次读流导致业务拿到空 body）
            DeveloperConfig dev = verifier.verify(
                    http.getMethod(), http.getRequestURI(), http.getQueryString(), rawBody,
                    ak, http.getHeader("X-Timestamp"), http.getHeader("X-Nonce"), http.getHeader("X-Signature"));
            Object data = h.handle(dev, rawBody);
            record(ak, http, 200, t0);
            return ResponseEntity.ok(ApiResult.ok(data));
        } catch (OpenApiException e) {
            record(ak, http, e.getHttpStatus(), t0);
            ResponseEntity.BodyBuilder builder = ResponseEntity.status(e.getHttpStatus())
                    .contentType(org.springframework.http.MediaType.APPLICATION_JSON);
            if (e.getRetryAfter() > 0) { // docs/11 §3：429 必带 Retry-After
                builder.header("Retry-After", String.valueOf(e.getRetryAfter()));
            }
            return builder.body(ApiResult.err(e.getCode(), e.getMessage()));
        } catch (RuleService.NotFoundException e) {
            record(ak, http, 404, t0);
            return ResponseEntity.status(HttpStatus.NOT_FOUND).body(ApiResult.err(40401, e.getMessage()));
        } catch (SubscribeService.NotFoundException e) {
            record(ak, http, 404, t0);
            throw e;
        } catch (SubscribeService.QuotaExceededException e) {
            record(ak, http, 429, t0);
            throw e;
        } catch (SubscribeService.SmsNotAllowedException e) {
            record(ak, http, 403, t0);
            throw e;
        } catch (SubscribeService.BadRequestException e) {
            record(ak, http, 400, t0);
            throw e;
        } catch (IllegalArgumentException e) {
            record(ak, http, 400, t0);
            throw e;
        }
    }

    private void record(String ak, HttpServletRequest http, int status, long t0) {
        verifier.recordUsage(ak == null ? "-" : ak, http.getRequestURI(), status, (System.nanoTime() - t0) / 1_000_000);
    }

    private static String readBody(HttpServletRequest http) {
        try (java.io.InputStream in = http.getInputStream()) {
            byte[] data = in.readNBytes(MAX_BODY_BYTES + 1);
            if (data.length > MAX_BODY_BYTES) {
                throw new IllegalArgumentException("request body too large");
            }
            return new String(data, java.nio.charset.StandardCharsets.UTF_8);
        } catch (IllegalArgumentException e) {
            throw e;
        } catch (Exception e) {
            return "";
        }
    }

    private static byte[] random16() {
        byte[] b = new byte[16];
        RNG.nextBytes(b);
        return b;
    }
}
