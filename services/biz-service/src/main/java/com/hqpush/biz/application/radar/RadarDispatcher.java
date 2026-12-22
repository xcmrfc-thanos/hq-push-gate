package com.hqpush.biz.application.radar;

import com.hqpush.biz.application.WebhookEndpointService;
import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.StrategyRadarMapper;
import com.hqpush.biz.domain.WebhookEndpoint;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * 雷达多端点派发与触发日志落库：按绑定端点/默认渠道发送 radar_enter/radar_exit 并逐次写日志。
 */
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

    private final StrategyRadarMapper mapper;
    private final WebhookEndpointService endpointService;
    private final HookPusher hookPusher;

    public RadarDispatcher(StrategyRadarMapper mapper, WebhookEndpointService endpointService,
                           HookPusher hookPusher) {
        this.mapper = mapper;
        this.endpointService = endpointService;
        this.hookPusher = hookPusher;
    }

    public DispatchSummary dispatchGroup(StrategyRadar radar, List<Map<String, Object>> symbols,
                                         String eventType, boolean forceNotify) {
        List<WebhookEndpoint> targets = resolveEndpoints(radar);
        List<String> boundIds = RadarJson.parseStringList(radar.getEndpointIdsJson());
        if (!boundIds.isEmpty() && targets.isEmpty()) {
            String error = "bound endpoints disabled or deleted";
            log.warn("radar {} explicit bound endpoints disabled or deleted (count={})",
                    radar.getId(), boundIds.size());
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
            for (WebhookEndpoint ep : targets) {
                if (!forceNotify && ep.getTradingHoursOnly() == 1
                        && !MarketCalendar.isTradingHours(radar.getMarket())) {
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
        long triggerTs = System.currentTimeMillis();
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

    private void insertLog(StrategyRadar radar, List<Map<String, Object>> symbols, String eventType,
                           String channel, WebhookEndpoint ep, boolean delivered,
                           Integer statusCode, Long latencyMs, String errorMsg) {
        RadarTriggerLog entry = new RadarTriggerLog();
        entry.setRadarId(radar.getId());
        entry.setUserId(radar.getUserId());
        entry.setEventType(eventType);
        entry.setSymbolsJson(RadarJson.toJson(symbols));
        entry.setHitCount(symbols.size());
        entry.setChannel(channel);
        if (ep != null) {
            entry.setEndpointId(ep.getId());
            entry.setEndpointName(ep.getName());
        }
        entry.setDelivered(delivered ? 1 : 0);
        entry.setStatusCode(statusCode);
        entry.setLatencyMs(latencyMs);
        entry.setErrorMsg(errorMsg);
        mapper.insertLog(entry);
    }

    private List<WebhookEndpoint> resolveEndpoints(StrategyRadar radar) {
        if (endpointService == null || radar.getEndpointIdsJson() == null
                || radar.getEndpointIdsJson().isBlank()) {
            return List.of();
        }
        List<String> ids = RadarJson.parseStringList(radar.getEndpointIdsJson());
        if (ids.isEmpty()) {
            return List.of();
        }
        List<WebhookEndpoint> rows = endpointService.resolveOwnedEnabled(radar.getUserId(), ids);
        return rows == null ? List.of() : rows;
    }
}
