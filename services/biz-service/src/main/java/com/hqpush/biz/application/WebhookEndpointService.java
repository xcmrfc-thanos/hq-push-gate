package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.application.exception.QuotaExceededException;
import com.hqpush.biz.application.exception.SecretStorageUnavailableException;
import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.infrastructure.client.AlertProxyService;
import com.hqpush.biz.infrastructure.persistence.WebhookEndpointMapper;
import com.hqpush.biz.infrastructure.security.SafeUrlValidator;
import com.hqpush.biz.infrastructure.security.SecretBox;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.time.ZoneId;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * 多端点 Webhook/IM 通知管理服务（CRUD、{@link SecretBox} 严格加密、静默时段校验与 12 规范变量模板预览）。
 */
@Service
public class WebhookEndpointService {

    private static final Logger log = LoggerFactory.getLogger(WebhookEndpointService.class);
    private static final int MAX_ENDPOINTS_PER_USER = 20;
    private static final Set<String> ALLOWED_TYPES = Set.of("webhook", "feishu", "dd", "wecom");
    private static final Pattern HHMM = Pattern.compile("^([01]\\d|2[0-3]):[0-5]\\d$");
    private static final Pattern VAR = Pattern.compile("\\{\\{\\s*([A-Za-z0-9_]+)\\s*\\}\\}");

    private final WebhookEndpointMapper mapper;
    private final AlertProxyService alertProxy;
    private final SecretBox secretBox;
    private final ObjectMapper objectMapper;

    public WebhookEndpointService(WebhookEndpointMapper mapper,
                                  AlertProxyService alertProxy,
                                  SecretBox secretBox,
                                  ObjectMapper objectMapper) {
        this.mapper = mapper;
        this.alertProxy = alertProxy;
        this.secretBox = secretBox;
        this.objectMapper = objectMapper;
    }

    public List<Map<String, Object>> listMasked(String userId) {
        List<Map<String, Object>> out = new ArrayList<>();
        for (WebhookEndpoint ep : mapper.listByUser(userId)) {
            out.add(toView(ep));
        }
        return out;
    }

    public WebhookEndpoint getOwned(String userId, String id) {
        WebhookEndpoint ep = mapper.findById(id);
        if (ep == null || !Objects.equals(ep.getUserId(), userId)) {
            throw new NotFoundException("webhook endpoint not found");
        }
        return ep;
    }

    /** 批量校验端点归属且处于启用状态，按输入顺序去重返回。 */
    public List<WebhookEndpoint> resolveOwnedEnabled(String userId, List<String> ids) {
        if (ids == null || ids.isEmpty()) {
            return List.of();
        }
        List<String> wanted = ids.stream()
                .filter(id -> id != null && !id.isBlank())
                .map(String::trim)
                .distinct()
                .toList();
        if (wanted.isEmpty()) {
            return List.of();
        }
        List<WebhookEndpoint> rows = mapper.findOwnedEnabledByIds(userId, toPgArray(wanted));
        if (rows == null || rows.isEmpty()) {
            return List.of();
        }
        Map<String, WebhookEndpoint> byId = new HashMap<>();
        for (WebhookEndpoint row : rows) {
            if (row != null && row.getId() != null) {
                byId.put(row.getId(), row);
            }
        }
        List<WebhookEndpoint> out = new ArrayList<>(wanted.size());
        for (String id : wanted) {
            WebhookEndpoint ep = byId.get(id);
            if (ep != null) {
                out.add(ep);
            }
        }
        return out;
    }

    static String toPgArray(List<String> ids) {
        StringBuilder sb = new StringBuilder("{");
        for (int i = 0; i < ids.size(); i++) {
            if (i > 0) {
                sb.append(',');
            }
            String id = ids.get(i).replace("\\", "\\\\").replace("\"", "\\\"");
            sb.append('"').append(id).append('"');
        }
        return sb.append('}').toString();
    }

    @Transactional
    public Map<String, Object> create(String userId, String name, String endpointType, String url,
                                      String secret, String templateBody, boolean tradingHoursOnly,
                                      String quietHoursJson, Integer batchWindowSec) {
        mapper.lockUser(userId);
        if (mapper.countByUser(userId) >= MAX_ENDPOINTS_PER_USER) {
            throw new QuotaExceededException("maximum webhook endpoints reached (" + MAX_ENDPOINTS_PER_USER + ")");
        }
        WebhookEndpoint ep = new WebhookEndpoint();
        ep.setUserId(userId);
        ep.setHealthStatus("healthy");
        ep.setConsecutiveFailures(0);
        applyFields(ep, name, endpointType, url, secret, templateBody, tradingHoursOnly, true, true);
        ep.setQuietHoursJson(normalizeQuietHoursJson(quietHoursJson));
        ep.setBatchWindowSec(validateBatchWindow(batchWindowSec == null ? 0 : batchWindowSec));
        mapper.insert(ep);
        return toView(ep);
    }

    public Map<String, Object> update(String userId, String id, String name, String endpointType, String url,
                                      String secret, String templateBody, boolean tradingHoursOnly,
                                      boolean enabled, boolean clearSecret, String quietHoursJson,
                                      Integer batchWindowSec, boolean quietHoursProvided,
                                      boolean batchWindowProvided) {
        WebhookEndpoint cur = getOwned(userId, id);
        boolean updateSecret = !clearSecret && secret != null && !secret.isBlank() && !secret.contains("***");
        applyFields(cur, name, endpointType, url, secret, templateBody, tradingHoursOnly, enabled, updateSecret);
        if (clearSecret) {
            cur.setSecret(null);
        }
        if (quietHoursProvided) {
            cur.setQuietHoursJson(normalizeQuietHoursJson(quietHoursJson));
        }
        if (batchWindowProvided) {
            cur.setBatchWindowSec(validateBatchWindow(batchWindowSec == null ? 0 : batchWindowSec));
        }
        if (cur.getHealthStatus() == null || cur.getHealthStatus().isBlank()) {
            cur.setHealthStatus("healthy");
        }
        mapper.update(cur);
        return toView(cur);
    }

    public void delete(String userId, String id) {
        getOwned(userId, id);
        mapper.delete(id, userId);
    }

    public Map<String, Object> testEndpoint(String userId, String id) {
        WebhookEndpoint ep = getOwned(userId, id);
        Map<String, Object> payload = new LinkedHashMap<>();
        payload.put("user_id", userId);
        payload.put("endpoint_id", ep.getId());
        payload.put("name", ep.getName());
        payload.put("endpoint_type", ep.getEndpointType());
        payload.put("target_url", ep.getUrl());
        payload.put("target_secret", decryptSecret(ep.getSecret()));
        payload.put("template_body", ep.getTemplateBody() == null ? "" : ep.getTemplateBody());
        Map<String, Object> result = alertProxy.testEndpoint(payload);
        int code = result != null && result.get("code") instanceof Number n ? n.intValue() : -1;
        if (code == 0) {
            mapper.markHealthy(ep.getId(), userId);
            ep.setHealthStatus("healthy");
            ep.setConsecutiveFailures(0);
            ep.setLastErrorAt(null);
        }
        return result;
    }

    /**
     * 端点模板实时预览（纯内存渲染，统一对齐 12 个规范模板变量）。
     */
    public Map<String, Object> previewTemplate(String endpointType, String templateBody) {
        if (endpointType != null && !endpointType.isBlank()) {
            String type = endpointType.trim().toLowerCase(Locale.ROOT);
            if (!ALLOWED_TYPES.contains(type)) {
                throw new BadRequestException("endpointType must be webhook|feishu|dd|wecom");
            }
        }
        if (templateBody != null && templateBody.length() > 4000) {
            throw new BadRequestException("templateBody exceeds 4000 chars");
        }
        Map<String, String> sample = canonicalSampleVars();
        String rendered = renderTemplate(templateBody == null ? "" : templateBody, sample);
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("rendered", rendered);
        out.put("sample", sample);
        out.put("variables", List.copyOf(sample.keySet()));
        return out;
    }

    /** 12 个统一规范模板变量示例（与 notify 渲染口径一致）。 */
    public static Map<String, String> canonicalSampleVars() {
        Map<String, String> sample = new LinkedHashMap<>();
        sample.put("event_type", "radar_enter");
        sample.put("market", "A_SHARE");
        sample.put("trigger_time", "2026-12-29 10:30:00");
        sample.put("symbol", "600519");
        sample.put("name", "贵州茅台");
        sample.put("price", "1500.00");
        sample.put("pct", "+3.52%");
        sample.put("title", "[A_SHARE] 600519 策略命中");
        sample.put("detail", "last 1500.00 > threshold 1450");
        sample.put("radar_name", "均线多头雷达");
        sample.put("count", "2");
        sample.put("symbols_text", "贵州茅台(600519) 1500.00 (+3.52%)\n五粮液(000858) 142.50 (+2.18%)");
        return sample;
    }

    private static String renderTemplate(String template, Map<String, String> vars) {
        if (template == null || template.isEmpty()) {
            return "";
        }
        Matcher m = VAR.matcher(template);
        StringBuilder sb = new StringBuilder();
        while (m.find()) {
            String value = vars.get(m.group(1));
            m.appendReplacement(sb, Matcher.quoteReplacement(value == null ? m.group(0) : value));
        }
        m.appendTail(sb);
        return sb.toString();
    }

    /** 校验并规范化静默时段 JSON（{@code {"start":"HH:mm","end":"HH:mm","tz":"Asia/Shanghai"}}）。 */
    String normalizeQuietHoursJson(String raw) {
        if (raw == null || raw.isBlank()) {
            return null;
        }
        try {
            JsonNode n = objectMapper.readTree(raw);
            if (n == null || !n.isObject()) {
                throw new IllegalArgumentException("quietHoursJson must be a JSON object");
            }
            String start = n.path("start").asText("");
            String end = n.path("end").asText("");
            String tz = n.path("tz").asText("");
            if (tz.isBlank()) {
                tz = "Asia/Shanghai";
            }
            if (!HHMM.matcher(start).matches() || !HHMM.matcher(end).matches()) {
                throw new IllegalArgumentException("quietHours start/end must be HH:mm");
            }
            try {
                ZoneId.of(tz);
            } catch (Exception e) {
                throw new IllegalArgumentException("invalid quietHours tz: " + tz);
            }
            ObjectNode out = objectMapper.createObjectNode();
            out.put("start", start);
            out.put("end", end);
            out.put("tz", tz);
            return out.toString();
        } catch (IllegalArgumentException e) {
            throw new BadRequestException("invalid quietHoursJson: " + e.getMessage());
        } catch (Exception e) {
            throw new BadRequestException("quietHoursJson is not valid JSON");
        }
    }

    private static int validateBatchWindow(int batchWindowSec) {
        if (batchWindowSec < 0 || batchWindowSec > 3600) {
            throw new BadRequestException("batchWindowSec must be in 0..3600");
        }
        return batchWindowSec;
    }

    /** 严格 fail-closed 解密端点密钥：空串允许，非空值必须为合法 {@code v1:} 密文。 */
    public String decryptSecret(String stored) {
        if (stored == null || stored.isBlank()) {
            return "";
        }
        try {
            return secretBox.decrypt(stored);
        } catch (SecretStorageUnavailableException e) {
            throw e;
        } catch (Exception e) {
            log.warn("decrypt endpoint secret failed: {}", e.getMessage());
            throw new SecretStorageUnavailableException(
                    "endpoint secret decrypt failed (master key unavailable or ciphertext invalid)");
        }
    }

    private void applyFields(WebhookEndpoint ep, String name, String endpointType, String url,
                             String secret, String templateBody, boolean tradingHoursOnly,
                             boolean enabled, boolean updateSecret) {
        if (name == null || name.isBlank() || name.trim().length() > 64) {
            throw new BadRequestException("endpoint name required (1..64 chars)");
        }
        String type = (endpointType == null || endpointType.isBlank())
                ? "webhook" : endpointType.trim().toLowerCase(Locale.ROOT);
        if (!ALLOWED_TYPES.contains(type)) {
            throw new BadRequestException("endpointType must be webhook|feishu|dd|wecom");
        }
        String safeUrl = SafeUrlValidator.validateHttpsUrl(url, 512);
        if (templateBody != null && templateBody.length() > 4000) {
            throw new BadRequestException("templateBody exceeds 4000 chars");
        }
        ep.setName(name.trim());
        ep.setEndpointType(type);
        ep.setUrl(safeUrl);
        ep.setTemplateBody(templateBody == null || templateBody.isBlank() ? null : templateBody);
        ep.setTradingHoursOnly(tradingHoursOnly);
        ep.setEnabled(enabled);
        if (updateSecret) {
            ep.setSecret(secret == null || secret.isBlank() ? null : secretBox.encrypt(secret.trim()));
        }
    }

    private static Map<String, Object> toView(WebhookEndpoint ep) {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("id", ep.getId());
        m.put("name", ep.getName());
        m.put("endpointType", ep.getEndpointType());
        m.put("url", ep.getUrl());
        boolean hasSecret = ep.getSecret() != null && !ep.getSecret().isBlank();
        m.put("hasSecret", hasSecret);
        m.put("secretMasked", hasSecret ? "********" : "");
        m.put("templateBody", ep.getTemplateBody() == null ? "" : ep.getTemplateBody());
        m.put("tradingHoursOnly", ep.isTradingHoursOnly());
        m.put("quietHoursJson", ep.getQuietHoursJson() == null ? "" : ep.getQuietHoursJson());
        m.put("batchWindowSec", ep.getBatchWindowSec());
        m.put("healthStatus", ep.getHealthStatus() == null || ep.getHealthStatus().isBlank()
                ? "healthy" : ep.getHealthStatus());
        m.put("consecutiveFailures", ep.getConsecutiveFailures());
        m.put("lastErrorAt", ep.getLastErrorAt());
        m.put("enabled", ep.isEnabled());
        m.put("createdAt", ep.getCreatedAt());
        return m;
    }
}
