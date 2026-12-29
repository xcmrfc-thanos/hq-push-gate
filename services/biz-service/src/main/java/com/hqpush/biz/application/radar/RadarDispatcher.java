package com.hqpush.biz.application.radar;

import com.fasterxml.jackson.databind.JsonNode;
import com.hqpush.biz.application.WebhookEndpointService;
import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.infrastructure.client.AlertProxyService;
import com.hqpush.biz.infrastructure.persistence.StrategyRadarMapper;
import com.hqpush.rulecore.calendar.MarketCalendar;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.stereotype.Component;

import java.time.Clock;
import java.time.Instant;
import java.time.LocalTime;
import java.time.ZoneId;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * 策略雷达多端点派发与触发日志落库组件。
 *
 * <p>派发前校验端点健康度（{@code healthStatus}）、静默时段（{@code quietHoursJson}）及市场交易时段，
 * 出站载荷携带 {@code endpoint_id} 供 notify 记录与熔断统计。</p>
 */
@Component
public class RadarDispatcher {

    private static final Logger log = LoggerFactory.getLogger(RadarDispatcher.class);

    @FunctionalInterface
    public interface HookPusher {
        Map<String, Object> push(Map<String, Object> payload);
    }

    public record DeliveryResult(boolean delivered, Integer statusCode, Long latencyMs, String errorMsg) {
    }

    public record DispatchSummary(boolean pushed, boolean delivered, Integer statusCode,
                                  Long latencyMs, String errorMsg) {
    }

    /** 单次雷达评估预解析后的端点快照，避免 ENTER/EXIT 两次派发重复查库。 */
    public record ResolvedEndpoints(List<String> boundIds, List<WebhookEndpoint> targets) {
    }

    private final StrategyRadarMapper mapper;
    private final WebhookEndpointService endpointService;
    private final HookPusher hookPusher;
    private final RadarJson radarJson;
    private final Clock clock;

    @Autowired
    public RadarDispatcher(StrategyRadarMapper mapper,
                           WebhookEndpointService endpointService,
                           AlertProxyService alertProxy,
                           RadarJson radarJson) {
        this(mapper, endpointService, alertProxy::pushRadarHook, radarJson, Clock.systemUTC());
    }

    public RadarDispatcher(StrategyRadarMapper mapper,
                           WebhookEndpointService endpointService,
                           HookPusher hookPusher,
                           RadarJson radarJson,
                           Clock clock) {
        this.mapper = mapper;
        this.endpointService = endpointService;
        this.hookPusher = hookPusher;
        this.radarJson = radarJson;
        this.clock = clock == null ? Clock.systemUTC() : clock;
    }

    public ResolvedEndpoints resolveEndpoints(StrategyRadar radar) {
        List<String> boundIds = radarJson.parseStringList(radar.getEndpointIdsJson());
        if (endpointService == null || boundIds.isEmpty()) {
            return new ResolvedEndpoints(boundIds, List.of());
        }
        List<WebhookEndpoint> rows = endpointService.resolveOwnedEnabled(radar.getUserId(), boundIds);
        return new ResolvedEndpoints(boundIds, rows == null ? List.of() : rows);
    }

    public DispatchSummary dispatchGroup(StrategyRadar radar, List<Map<String, Object>> symbols,
                                         String eventType, boolean forceNotify) {
        return dispatchGroup(radar, symbols, eventType, forceNotify, resolveEndpoints(radar));
    }

    public DispatchSummary dispatchGroup(StrategyRadar radar, List<Map<String, Object>> symbols,
                                         String eventType, boolean forceNotify,
                                         ResolvedEndpoints resolved) {
        ResolvedEndpoints epState = resolved == null ? resolveEndpoints(radar) : resolved;
        List<WebhookEndpoint> targets = epState.targets();
        List<String> boundIds = epState.boundIds();
        if (!boundIds.isEmpty() && targets.isEmpty()) {
            String error = "bound endpoints disabled or deleted";
            log.warn("radar {} bound endpoints disabled or deleted count={}", radar.getId(), boundIds.size());
            insertLog(radar, symbols, eventType, radar.getChannelPrefer(), null,
                    false, null, null, error);
            return new DispatchSummary(true, false, null, null, error);
        }
        boolean pushed = false;
        boolean delivered = false;
        Integer statusCode = null;
        Long latencyMs = null;
        String errorMsg = null;
        if (!targets.isEmpty()) {
            Instant now = clock.instant();
            for (WebhookEndpoint ep : targets) {
                if (!forceNotify && shouldSkipEndpoint(radar, ep, now)) {
                    continue;
                }
                pushed = true;
                DeliveryResult dr = dispatchOne(radar, symbols, ep, ep.getEndpointType(), eventType);
                if (dr.delivered()) {
                    delivered = true;
                } else {
                    errorMsg = dr.errorMsg();
                }
                statusCode = dr.statusCode();
                latencyMs = dr.latencyMs();
            }
        } else {
            pushed = true;
            DeliveryResult dr = dispatchOne(radar, symbols, null, radar.getChannelPrefer(), eventType);
            delivered = dr.delivered();
            statusCode = dr.statusCode();
            latencyMs = dr.latencyMs();
            errorMsg = dr.errorMsg();
        }
        return new DispatchSummary(pushed, delivered, statusCode, latencyMs, errorMsg);
    }

    public DeliveryResult dispatchOne(StrategyRadar radar, List<Map<String, Object>> symbols,
                                      WebhookEndpoint ep, String fallbackChannel, String eventType) {
        long triggerTs = clock.millis();
        String ch = ep != null ? ep.getEndpointType() : fallbackChannel;
        Map<String, Object> payload = new LinkedHashMap<>();
        payload.put("user_id", radar.getUserId());
        payload.put("radar_id", radar.getId());
        payload.put("radar_name", radar.getName());
        payload.put("channel", ch);
        payload.put("event_type", eventType);
        payload.put("market", radar.getMarket());
        payload.put("symbols", symbols);
        payload.put("trigger_ts", triggerTs);
        if (ep != null) {
            payload.put("endpoint_id", ep.getId());
            payload.put("endpoint_type", ep.getEndpointType());
            payload.put("target_url", ep.getUrl());
            payload.put("target_secret", endpointService.decryptSecret(ep.getSecret()));
            payload.put("template_body", ep.getTemplateBody() == null ? "" : ep.getTemplateBody());
        }

        boolean delivered = false;
        Integer statusCode = null;
        Long latencyMs = null;
        String errorMsg = null;
        try {
            Map<String, Object> resp = hookPusher.push(payload);
            delivered = Integer.valueOf(0).equals(resp.get("code"));
            @SuppressWarnings("unchecked")
            Map<String, Object> data = resp.get("data") instanceof Map<?, ?> m
                    ? (Map<String, Object>) m : Map.of();
            if (data.get("status_code") instanceof Number n) {
                statusCode = n.intValue();
            }
            if (data.get("latency_ms") instanceof Number n) {
                latencyMs = n.longValue();
            }
            if (!delivered) {
                errorMsg = RadarJson.truncate(String.valueOf(resp.getOrDefault("msg", "push failed")), 250);
            }
        } catch (Exception ex) {
            delivered = false;
            errorMsg = RadarJson.truncate(ex.getMessage(), 250);
        }

        insertLog(radar, symbols, eventType, ch, ep, delivered, statusCode, latencyMs, errorMsg);
        return new DeliveryResult(delivered, statusCode, latencyMs, errorMsg);
    }

    /** 判定定时派发是否应跳过端点：熔断非健康状态、静默时段或非交易时段。 */
    boolean shouldSkipEndpoint(StrategyRadar radar, WebhookEndpoint ep, Instant now) {
        if (ep.getHealthStatus() != null && !ep.getHealthStatus().isBlank()
                && !"healthy".equalsIgnoreCase(ep.getHealthStatus())) {
            log.info("skip unhealthy endpoint id={} health={} radar={}",
                    ep.getId(), ep.getHealthStatus(), radar.getId());
            return true;
        }
        if (ep.isTradingHoursOnly() && !MarketCalendar.isTradingHours(radar.getMarket(), now)) {
            return true;
        }
        if (isInQuietHours(ep.getQuietHoursJson(), now)) {
            log.info("skip endpoint in quiet hours id={} radar={}", ep.getId(), radar.getId());
            return true;
        }
        return false;
    }

    /** 校验指定时刻是否落入端点静默时段（支持跨午夜区间，如 {@code 22:00..08:00}）。 */
    public boolean isInQuietHours(String quietHoursJson, Instant now) {
        if (quietHoursJson == null || quietHoursJson.isBlank()) {
            return false;
        }
        try {
            JsonNode node = radarJson.readTree(quietHoursJson);
            if (node == null || !node.isObject()) {
                return false;
            }
            String startStr = node.path("start").asText("");
            String endStr = node.path("end").asText("");
            String tzStr = node.path("tz").asText("Asia/Shanghai");
            if (startStr.isBlank() || endStr.isBlank()) {
                return false;
            }
            LocalTime start = LocalTime.parse(startStr);
            LocalTime end = LocalTime.parse(endStr);
            if (start.equals(end)) {
                return false;
            }
            ZoneId zone = ZoneId.of(tzStr.isBlank() ? "Asia/Shanghai" : tzStr);
            LocalTime current = now.atZone(zone).toLocalTime();
            if (start.isBefore(end)) {
                return !current.isBefore(start) && current.isBefore(end);
            }
            return !current.isBefore(start) || current.isBefore(end);
        } catch (Exception e) {
            return false;
        }
    }

    private void insertLog(StrategyRadar radar, List<Map<String, Object>> symbols, String eventType,
                           String channel, WebhookEndpoint ep, boolean delivered,
                           Integer statusCode, Long latencyMs, String errorMsg) {
        RadarTriggerLog entry = new RadarTriggerLog();
        entry.setRadarId(radar.getId());
        entry.setUserId(radar.getUserId());
        entry.setEventType(eventType);
        entry.setSymbolsJson(radarJson.toJson(symbols));
        entry.setHitCount(symbols.size());
        entry.setChannel(channel);
        if (ep != null) {
            entry.setEndpointId(ep.getId());
            entry.setEndpointName(ep.getName());
        }
        entry.setDelivered(delivered);
        entry.setStatusCode(statusCode);
        entry.setLatencyMs(latencyMs);
        entry.setErrorMsg(errorMsg);
        mapper.insertLog(entry);
    }
}
