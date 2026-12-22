package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.domain.WebhookEndpointMapper;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Service;

import java.time.ZoneId;
import java.util.*;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** 多端点 Hook 管理用例（docs/14 P3-1 / P3-2）：CRUD、密文存储/脱敏、一键连通性测试。 */
@Service
public class WebhookEndpointService {

    private static final Logger log = LoggerFactory.getLogger(WebhookEndpointService.class);
    private static final int MAX_ENDPOINTS_PER_USER = 20;
    private static final Set<String> ALLOWED_TYPES = Set.of("webhook", "feishu", "dd", "wecom");
    private static final ObjectMapper OM = new ObjectMapper();
    private static final Pattern HHMM = Pattern.compile("^([01]\\d|2[0-3]):[0-5]\\d$");
    private static final Pattern VAR = Pattern.compile("\\{\\{\\s*([A-Za-z0-9_]+)\\s*\\}\\}");

    private final WebhookEndpointMapper mapper;
    private final AlertProxyService alertProxy;
    private final boolean prod;

    public WebhookEndpointService(WebhookEndpointMapper mapper, AlertProxyService alertProxy,
                                  @Value("${hq.profile:dev}") String profile) {
        this.mapper = mapper;
        this.alertProxy = alertProxy;
        this.prod = "prod".equals(profile);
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
            throw new RuleService.NotFoundException("webhook endpoint not found");
        }
        return ep;
    }

    public List<WebhookEndpoint> resolveOwnedEnabled(String userId, List<String> ids) {
        if (ids == null || ids.isEmpty()) {
            return List.of();
        }
        List<String> wanted = ids.stream().filter(id -> id != null && !id.isBlank())
                .map(String::trim).distinct().toList();
        if (wanted.isEmpty()) {
            return List.of();
        }
        // 单次 WHERE user_id = ? AND enabled = 1 AND id = ANY(?) 查询，消除逐 ID N+1。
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

    /** 构造 PostgreSQL uuid[] 字面量（仅用于 ANY(#{ids}) 参数绑定；对引号/反斜杠转义）。 */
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

    @org.springframework.transaction.annotation.Transactional
    public Map<String, Object> create(String userId, String name, String endpointType, String url,
                                      String secret, String templateBody, boolean tradingHoursOnly) {
        return create(userId, name, endpointType, url, secret, templateBody, tradingHoursOnly, null, 0);
    }

    @org.springframework.transaction.annotation.Transactional
    public Map<String, Object> create(String userId, String name, String endpointType, String url,
                                      String secret, String templateBody, boolean tradingHoursOnly,
                                      String quietHoursJson, Integer batchWindowSec) {
        mapper.lockUser(userId); // 串行化同用户创建，防并发绕过 20 条上限
        if (mapper.countByUser(userId) >= MAX_ENDPOINTS_PER_USER) {
            throw new RuleService.QuotaExceededException("最多创建 " + MAX_ENDPOINTS_PER_USER + " 个 Hook 端点");
        }
        WebhookEndpoint ep = new WebhookEndpoint();
        ep.setUserId(userId);
        ep.setHealthStatus("healthy");
        ep.setConsecutiveFailures(0);
        applyFields(ep, name, endpointType, url, secret, templateBody, tradingHoursOnly, 1, true);
        ep.setQuietHoursJson(normalizeQuietHoursJson(quietHoursJson));
        ep.setBatchWindowSec(validateBatchWindow(batchWindowSec == null ? 0 : batchWindowSec));
        mapper.insert(ep);
        return toView(ep);
    }

    public Map<String, Object> update(String userId, String id, String name, String endpointType, String url,
                                      String secret, String templateBody, boolean tradingHoursOnly, int enabled) {
        return update(userId, id, name, endpointType, url, secret, templateBody, tradingHoursOnly, enabled, false);
    }

    /** 更新端点；clearSecret=true 时显式清除已保存密钥（优先于 secret 字段）。 */
    public Map<String, Object> update(String userId, String id, String name, String endpointType, String url,
                                      String secret, String templateBody, boolean tradingHoursOnly, int enabled,
                                      boolean clearSecret) {
        return update(userId, id, name, endpointType, url, secret, templateBody, tradingHoursOnly, enabled,
                clearSecret, null, null, false, false);
    }

    public Map<String, Object> update(String userId, String id, String name, String endpointType, String url,
                                      String secret, String templateBody, boolean tradingHoursOnly, int enabled,
                                      boolean clearSecret, String quietHoursJson, Integer batchWindowSec) {
        return update(userId, id, name, endpointType, url, secret, templateBody, tradingHoursOnly, enabled,
                clearSecret, quietHoursJson, batchWindowSec, quietHoursJson != null, batchWindowSec != null);
    }

    public Map<String, Object> update(String userId, String id, String name, String endpointType, String url,
                                      String secret, String templateBody, boolean tradingHoursOnly, int enabled,
                                      boolean clearSecret, String quietHoursJson, Integer batchWindowSec,
                                      boolean quietHoursProvided, boolean batchWindowProvided) {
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
     * 端点模板实时预览：纯内存基于内置模拟行情渲染变量，不发起任何网络请求。
     * 支持 {{symbol}} / {{name}} / {{price}} / {{pct}} / {{hit_reason}} / {{event_type}}。
     */
    public Map<String, Object> previewTemplate(String endpointType, String templateBody) {
        if (endpointType != null && !endpointType.isBlank()) {
            String type = endpointType.trim().toLowerCase(Locale.ROOT);
            if (!ALLOWED_TYPES.contains(type)) {
                throw new RuleService.BadRequestException("endpointType must be webhook|feishu|dd|wecom");
            }
        }
        if (templateBody != null && templateBody.length() > 4000) {
            throw new RuleService.BadRequestException("templateBody exceeds 4000 chars");
        }
        Map<String, String> sample = new LinkedHashMap<>();
        sample.put("symbol", "600519");
        sample.put("name", "贵州茅台");
        sample.put("price", "1500.00");
        sample.put("pct", "+3.52%");
        sample.put("hit_reason", "MA5 上穿 MA20 且成交量放大");
        sample.put("event_type", "radar_enter");
        String rendered = renderTemplate(templateBody == null ? "" : templateBody, sample);
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("rendered", rendered);
        out.put("sample", sample);
        return out;
    }

    private static String renderTemplate(String template, Map<String, String> vars) {
        if (template == null || template.isEmpty()) {
            return "";
        }
        Matcher m = VAR.matcher(template);
        StringBuilder sb = new StringBuilder();
        while (m.find()) {
            String key = m.group(1);
            String value = vars.get(key);
            if (value == null) {
                m.appendReplacement(sb, Matcher.quoteReplacement(m.group(0)));
            } else {
                m.appendReplacement(sb, Matcher.quoteReplacement(value));
            }
        }
        m.appendTail(sb);
        return sb.toString();
    }

    /** 静默时段 JSON 校验与规范化：固定 {start,end,tz}，支持跨午夜；null/空串=关闭。 */
    static String normalizeQuietHoursJson(String raw) {
        if (raw == null || raw.isBlank()) {
            return null;
        }
        try {
            JsonNode n = OM.readTree(raw);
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
            com.fasterxml.jackson.databind.node.ObjectNode out = OM.createObjectNode();
            out.put("start", start);
            out.put("end", end);
            out.put("tz", tz);
            return out.toString();
        } catch (IllegalArgumentException e) {
            throw new RuleService.BadRequestException("invalid quietHoursJson: " + e.getMessage());
        } catch (Exception e) {
            throw new RuleService.BadRequestException("quietHoursJson is not valid JSON");
        }
    }

    private static int validateBatchWindow(int batchWindowSec) {
        if (batchWindowSec < 0 || batchWindowSec > 3600) {
            throw new RuleService.BadRequestException("batchWindowSec must be in 0..3600");
        }
        return batchWindowSec;
    }

    /** 存量明文端点 secret 回填为 v1: 密文（幂等；主密钥缺失抛 503/50311）。 */
    public int backfillPlaintextSecrets() {
        List<WebhookEndpoint> rows = mapper.findPlaintextSecrets();
        if (rows == null || rows.isEmpty()) {
            return 0;
        }
        int n = 0;
        for (WebhookEndpoint row : rows) {
            String enc;
            try {
                enc = SecretBox.encrypt(row.getSecret());
            } catch (IllegalStateException e) {
                throw new SecretStorageUnavailableException(
                        "HQ_MASTER_KEYS not configured; cannot backfill plaintext endpoint secret");
            }
            n += mapper.updateSecretIfPlaintext(row.getId(), enc);
        }
        return n;
    }

    public String decryptSecret(String stored) {
        if (stored == null || stored.isBlank()) {
            return "";
        }
        if (!stored.startsWith("v1:")) {
            return stored;
        }
        try {
            return SecretBox.decrypt(stored);
        } catch (Exception e) {
            log.warn("decrypt endpoint secret failed: {}", e.getMessage());
            throw new SecretStorageUnavailableException("endpoint secret decrypt failed (master key unavailable or ciphertext invalid)");
        }
    }

    private void applyFields(WebhookEndpoint ep, String name, String endpointType, String url, String secret,
                             String templateBody, boolean tradingHoursOnly, int enabled, boolean updateSecret) {
        if (name == null || name.isBlank() || name.trim().length() > 64) {
            throw new RuleService.BadRequestException("endpoint name required (1..64 chars)");
        }
        String type = (endpointType == null || endpointType.isBlank()) ? "webhook" : endpointType.trim().toLowerCase();
        if (!ALLOWED_TYPES.contains(type)) {
            throw new RuleService.BadRequestException("endpointType must be webhook|feishu|dd|wecom");
        }
        String safeUrl = SafeUrlValidator.validateHttpsUrl(url, 512);
        if (templateBody != null && templateBody.length() > 4000) {
            throw new RuleService.BadRequestException("templateBody exceeds 4000 chars");
        }
        ep.setName(name.trim());
        ep.setEndpointType(type);
        ep.setUrl(safeUrl);
        ep.setTemplateBody(templateBody == null || templateBody.isBlank() ? null : templateBody);
        ep.setTradingHoursOnly(tradingHoursOnly ? 1 : 0);
        ep.setEnabled(enabled);
        if (updateSecret) {
            ep.setSecret(encryptSecret(secret));
        }
    }

    private String encryptSecret(String plain) {
        if (plain == null || plain.isBlank()) {
            return null;
        }
        try {
            return SecretBox.encrypt(plain.trim());
        } catch (IllegalStateException e) {
            if (prod) {
                throw new SecretStorageUnavailableException("HQ_MASTER_KEYS not configured; refusing plaintext secret in prod");
            }
            log.warn("HQ_MASTER_KEYS not configured; endpoint secret stored plaintext (dev legacy 口径)");
            return plain.trim();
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
        // 不直接对密文 mask（会暴露 v1: 前缀）；固定脱敏标记
        m.put("secretMasked", hasSecret ? "********" : "");
        m.put("templateBody", ep.getTemplateBody() == null ? "" : ep.getTemplateBody());
        m.put("tradingHoursOnly", ep.getTradingHoursOnly() == 1);
        m.put("quietHoursJson", ep.getQuietHoursJson() == null ? "" : ep.getQuietHoursJson());
        m.put("batchWindowSec", ep.getBatchWindowSec());
        m.put("healthStatus", ep.getHealthStatus() == null || ep.getHealthStatus().isBlank()
                ? "healthy" : ep.getHealthStatus());
        m.put("consecutiveFailures", ep.getConsecutiveFailures());
        m.put("lastErrorAt", ep.getLastErrorAt());
        m.put("enabled", ep.getEnabled() == 1);
        m.put("createdAt", ep.getCreatedAt());
        return m;
    }
}
