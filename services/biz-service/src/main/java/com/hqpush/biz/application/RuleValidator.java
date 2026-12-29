package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.ForbiddenException;
import com.hqpush.biz.application.exception.QuotaExceededException;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.infrastructure.persistence.AlertRuleMapper;
import com.hqpush.biz.infrastructure.persistence.UserVipMapper;
import com.hqpush.rulecore.parser.ConditionParser;
import org.springframework.stereotype.Component;

import java.util.ArrayList;
import java.util.Date;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;

/**
 * 预警规则校验、配额门禁与多端点规范化组件。
 *
 * <p>条件 Schema 解析与规范化统一委托 {@link ConditionParser}（hq-rule-core）；同时校验套餐
 * {@code allow_sms} 权限、H5/API 共享配额与规则级 {@code endpointIds} 归属。</p>
 */
@Component
public class RuleValidator {

    public static final Set<String> ALLOWED_MARKETS = Set.of("A_SHARE", "HK", "US", "CRYPTO");
    public static final Set<String> ALLOWED_CHANNELS = Set.of("sms", "email", "dd", "feishu", "wecom", "webhook");

    private final AlertRuleMapper ruleMapper;
    private final UserVipMapper vipMapper;
    private final WebhookEndpointService endpointService;
    private final ObjectMapper objectMapper;

    public RuleValidator(AlertRuleMapper ruleMapper,
                         UserVipMapper vipMapper,
                         WebhookEndpointService endpointService,
                         ObjectMapper objectMapper) {
        this.ruleMapper = ruleMapper;
        this.vipMapper = vipMapper;
        this.endpointService = endpointService;
        this.objectMapper = objectMapper;
    }

    /** 校验并规范化规则主体字段（market / symbol / ruleType / channelPrefer / condition）。 */
    public void validateRule(AlertRule in) {
        if (in.getCondition() == null || in.getCondition().isBlank()) {
            throw new BadRequestException("condition required");
        }
        if (in.getMarket() == null || in.getMarket().isBlank()
                || in.getSymbol() == null || in.getSymbol().isBlank()) {
            throw new BadRequestException("market/symbol required");
        }
        String market = in.getMarket().trim().toUpperCase(Locale.ROOT);
        if (!ALLOWED_MARKETS.contains(market)) {
            throw new BadRequestException("unsupported market: " + in.getMarket());
        }
        in.setMarket(market);
        in.setSymbol(in.getSymbol().trim());
        if (in.getRuleType() == null || in.getRuleType().isBlank()) {
            throw new BadRequestException("ruleType required");
        }
        in.setRuleType(in.getRuleType().trim().toUpperCase(Locale.ROOT));
        if (in.getChannelPrefer() != null) {
            in.setChannelPrefer(normalizeChannelPrefer(in.getChannelPrefer()));
        }
        in.setCondition(canonicalizeCondition(in.getRuleType(), in.getCondition()));
    }

    /** 委托 hq-rule-core 校验并输出规范条件 JSON；非法输入转换为 400 {@link BadRequestException}。 */
    public String canonicalizeCondition(String ruleType, String conditionJson) {
        try {
            return ConditionParser.canonicalize(ruleType, conditionJson);
        } catch (IllegalArgumentException e) {
            throw new BadRequestException("invalid condition: " + e.getMessage());
        }
    }

    /** 渠道偏好白名单校验并归一化为小写。 */
    public static String normalizeChannelPrefer(String channelPrefer) {
        if (channelPrefer == null) {
            return null;
        }
        String ch = channelPrefer.trim().toLowerCase(Locale.ROOT);
        if (!ALLOWED_CHANNELS.contains(ch)) {
            throw new BadRequestException("unsupported channelPrefer: " + channelPrefer);
        }
        return ch;
    }

    /** 校验短信通道权限：套餐未开启或已过期时拒绝 {@code channelPrefer=sms}（HTTP 403 / code 40310）。 */
    public void checkChannelPermission(String userId, String channelPrefer) {
        String ch = normalizeChannelPrefer(channelPrefer);
        if (!"sms".equals(ch)) {
            return;
        }
        UserVip vip = effectiveVip(userId);
        if (!vip.isAllowSms()) {
            throw new ForbiddenException(40310, "current plan does not allow sms channel");
        }
    }

    /** 统一配额校验（H5 与 API 共享活跃规则总数，按入口来源分别对照 {@code h5_max_sub}/{@code api_max_sub}）。 */
    public void checkQuota(String userId, String entrySource) {
        UserVip vip = effectiveVip(userId);
        int cap = "api".equalsIgnoreCase(entrySource) ? vip.getApiMaxSub() : vip.getH5MaxSub();
        checkQuotaCap(userId, cap);
    }

    /** 按指定上限校验活跃规则配额。 */
    public void checkQuotaCap(String userId, int cap) {
        int total = ruleMapper.countActiveByUser(userId);
        if (total + 1 > cap) {
            throw new QuotaExceededException("subscription quota exceeded");
        }
    }

    /** 规范化并校验规则级多端点 ID 列表（去重、格式检查、归属及启用校验，写入 {@code endpointIdsJson}）。 */
    public void normalizeEndpoints(String userId, AlertRule rule) {
        List<String> raw = rule.getEndpointIds();
        if (raw == null) {
            return;
        }
        LinkedHashSet<String> clean = new LinkedHashSet<>();
        for (String id : raw) {
            if (id == null) {
                continue;
            }
            String trimmed = id.trim();
            if (trimmed.isEmpty()) {
                continue;
            }
            if (trimmed.length() > 64 || !trimmed.matches("[A-Za-z0-9_-]+")) {
                throw new BadRequestException("invalid endpointId: " + id);
            }
            clean.add(trimmed);
        }
        List<String> eps = new ArrayList<>(clean);
        if (!eps.isEmpty() && endpointService != null) {
            List<WebhookEndpoint> owned = endpointService.resolveOwnedEnabled(userId, eps);
            if (owned.size() != eps.size()) {
                throw new BadRequestException("endpointIds contains endpoint not owned or disabled");
            }
        }
        rule.setEndpointIds(eps);
        try {
            rule.setEndpointIdsJson(eps.isEmpty() ? null : objectMapper.writeValueAsString(eps));
        } catch (Exception e) {
            throw new BadRequestException("invalid endpointIds");
        }
    }

    /** 从数据库 {@code endpointIdsJson} 水化 {@code endpointIds} 列表供 HTTP 响应序列化。 */
    public AlertRule hydrateEndpoints(AlertRule rule) {
        if (rule == null) {
            return null;
        }
        if (rule.getEndpointIds() != null) {
            return rule;
        }
        String json = rule.getEndpointIdsJson();
        if (json == null || json.isBlank()) {
            rule.setEndpointIds(List.of());
            return rule;
        }
        try {
            JsonNode node = objectMapper.readTree(json);
            if (node == null || !node.isArray()) {
                rule.setEndpointIds(List.of());
                return rule;
            }
            List<String> ids = new ArrayList<>(node.size());
            for (JsonNode item : node) {
                if (item.isTextual()) {
                    ids.add(item.asText());
                }
            }
            rule.setEndpointIds(ids);
        } catch (Exception e) {
            rule.setEndpointIds(List.of());
        }
        return rule;
    }

    public List<AlertRule> hydrateEndpoints(List<AlertRule> rules) {
        if (rules == null) {
            return List.of();
        }
        for (AlertRule rule : rules) {
            hydrateEndpoints(rule);
        }
        return rules;
    }

    private UserVip effectiveVip(String userId) {
        UserVip p = vipMapper.findByUserId(userId);
        if (p == null || (p.getExpireTime() != null && !p.getExpireTime().after(new Date()))) {
            UserVip free = new UserVip();
            free.setUserId(userId);
            free.setPlanType("free");
            free.setH5MaxSub(5);
            free.setApiMaxSub(20);
            free.setAllowSms(false);
            free.setChannelDefault("email");
            return free;
        }
        return p;
    }
}
