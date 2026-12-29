package com.hqpush.biz.interfaces.controller;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.SubscribeService;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.DomainException;
import com.hqpush.biz.application.exception.OpenApiException;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.DeveloperConfig;
import com.hqpush.biz.infrastructure.security.OpenApiVerifier;
import com.hqpush.biz.interfaces.dto.ApiResult;
import jakarta.servlet.http.HttpServletRequest;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.http.HttpStatus;
import org.springframework.http.MediaType;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.time.Duration;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;

/**
 * 开放平台接口（{@code /open/v1/*}，统一 AK/SK 签名验签、用量计量与 per-AK 限流）。
 *
 * <p>订阅接口仅接受规范结构化字段（{@code symbol}/{@code ruleType}/{@code condition}），
 * 不再兼容旧阈值糖衣字段。</p>
 */
@RestController
@RequestMapping("/open/v1")
public class OpenApiController {

    private static final SecureRandom RNG = new SecureRandom();
    private static final int MAX_BODY_BYTES = 1 << 20;

    private final OpenApiVerifier verifier;
    private final SubscribeService subscribeService;
    private final StringRedisTemplate redis;
    private final ObjectMapper objectMapper;

    public OpenApiController(OpenApiVerifier verifier,
                             SubscribeService subscribeService,
                             StringRedisTemplate redis,
                             ObjectMapper objectMapper) {
        this.verifier = verifier;
        this.subscribeService = subscribeService;
        this.redis = redis;
        this.objectMapper = objectMapper;
    }

    @PostMapping("/ws-ticket")
    public ResponseEntity<Map<String, Object>> wsTicket(HttpServletRequest http) {
        return wrap(http, (dev, body) -> {
            String ticket = "tk_" + HexFormat.of().formatHex(random16());
            redis.opsForValue().set("open:ws:" + ticket, String.valueOf(dev.getUserId()), Duration.ofSeconds(60));
            return Map.of("ticket", ticket, "expires_in", 60, "ws", "/ws?token=<ticket>");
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
                    "push_mode", dev.getPushMode());
        });
    }

    @GetMapping("/alarm/subscriptions")
    public ResponseEntity<Map<String, Object>> subscriptions(HttpServletRequest http) {
        return wrap(http, (dev, body) -> subscribeService.listApi(dev.getUserId()));
    }

    @PostMapping("/alarm/subscribe")
    public ResponseEntity<Map<String, Object>> subscribe(HttpServletRequest http) {
        return wrap(http, (dev, body) -> {
            JsonNode req = parseJson(body);
            if (!req.hasNonNull("symbol") || !req.hasNonNull("ruleType") || !req.hasNonNull("condition")) {
                throw new BadRequestException("symbol, ruleType and condition required");
            }
            String market = req.path("market").asText("A_SHARE");
            String symbol = req.path("symbol").asText();
            String ruleType = req.path("ruleType").asText();
            JsonNode condNode = req.get("condition");
            String condJson = condNode.isTextual() ? condNode.asText() : condNode.toString();
            Integer cooldown = req.path("cooldownSec").isInt() ? req.path("cooldownSec").asInt() : null;
            String prefer = req.hasNonNull("channelPrefer") ? req.path("channelPrefer").asText() : null;
            List<String> endpointIds = parseEndpointIds(req.get("endpointIds"));

            AlertRule rule = subscribeService.subscribe(
                    dev.getUserId(), market, symbol, ruleType, condJson, cooldown, prefer, endpointIds);
            return Map.of(
                    "subscribe_id", rule.getId(),
                    "subscribe_key", rule.getSubscribeKey(),
                    "symbol", rule.getSymbol(),
                    "rule_type", rule.getRuleType());
        });
    }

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
            return objectMapper.readTree(body == null ? "{}" : body);
        } catch (Exception e) {
            throw new BadRequestException("invalid json body");
        }
    }

    private List<String> parseEndpointIds(JsonNode node) {
        if (node == null || node.isNull() || node.isMissingNode()) {
            return null;
        }
        try {
            return objectMapper.convertValue(node, new TypeReference<>() {});
        } catch (IllegalArgumentException e) {
            throw new BadRequestException("invalid endpointIds");
        }
    }

    private interface Handler {
        Object handle(DeveloperConfig dev, String body);
    }

    private ResponseEntity<Map<String, Object>> wrap(HttpServletRequest http, Handler handler) {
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
            DeveloperConfig dev = verifier.verify(
                    http.getMethod(), http.getRequestURI(), http.getQueryString(), rawBody,
                    ak, http.getHeader("X-Timestamp"), http.getHeader("X-Nonce"), http.getHeader("X-Signature"));
            Object data = handler.handle(dev, rawBody);
            record(ak, http, 200, t0);
            return ResponseEntity.ok(ApiResult.ok(data));
        } catch (OpenApiException e) {
            record(ak, http, e.getHttpStatus(), t0);
            ResponseEntity.BodyBuilder builder = ResponseEntity.status(e.getHttpStatus())
                    .contentType(MediaType.APPLICATION_JSON);
            if (e.getRetryAfter() > 0) {
                builder.header("Retry-After", String.valueOf(e.getRetryAfter()));
            }
            return builder.body(ApiResult.err(e.getCode(), e.getMessage()));
        } catch (DomainException e) {
            record(ak, http, e.httpStatus().value(), t0);
            throw e;
        } catch (IllegalArgumentException e) {
            record(ak, http, 400, t0);
            throw e;
        }
    }

    private void record(String ak, HttpServletRequest http, int status, long t0) {
        verifier.recordUsage(ak == null ? "-" : ak, http.getRequestURI(), status,
                (System.nanoTime() - t0) / 1_000_000L);
    }

    private static String readBody(HttpServletRequest http) {
        try (InputStream in = http.getInputStream()) {
            byte[] data = in.readNBytes(MAX_BODY_BYTES + 1);
            if (data.length > MAX_BODY_BYTES) {
                throw new IllegalArgumentException("request body too large");
            }
            return new String(data, StandardCharsets.UTF_8);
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
