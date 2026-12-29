package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.ForbiddenException;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.infrastructure.persistence.AlertRuleMapper;
import com.hqpush.biz.infrastructure.persistence.SymbolMetaMapper;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.util.List;
import java.util.Locale;
import java.util.Objects;
import java.util.UUID;
import java.util.regex.Pattern;

/**
 * 开放平台与订阅 API 用例（统一映射到 {@code alert_rule}，{@code source="api"}）。
 *
 * <p>仅接受规范结构化参数（{@code market}/{@code symbol}/{@code ruleType}/{@code condition}）；
 * 套餐读取复用 {@link CommerceService#planOf(String)}，避免覆盖用户已配置的 {@code channelDefault}。</p>
 */
@Service
public class SubscribeService {

    private static final Pattern SYMBOL_PATTERN = Pattern.compile("^[A-Za-z0-9._-]{1,32}$");

    private final AlertRuleMapper rules;
    private final SymbolMetaMapper symbolMeta;
    private final CommerceService commerce;
    private final RuleService ruleService;
    private final RuleValidator ruleValidator;

    public SubscribeService(AlertRuleMapper rules,
                            SymbolMetaMapper symbolMeta,
                            CommerceService commerce,
                            RuleService ruleService,
                            RuleValidator ruleValidator) {
        this.rules = rules;
        this.symbolMeta = symbolMeta;
        this.commerce = commerce;
        this.ruleService = ruleService;
        this.ruleValidator = ruleValidator;
    }

    public void checkSymbol(String market, String symbol) {
        if (symbolMeta.countListed(market, symbol) == 0) {
            throw new BadRequestException("unknown symbol: " + market + " " + symbol);
        }
    }

    public UserVip planOf(String userId) {
        return commerce.planOf(userId);
    }

    public void checkQuota(String userId, String entrySource) {
        UserVip plan = commerce.planOf(userId);
        int cap = "api".equalsIgnoreCase(entrySource) ? plan.getApiMaxSub() : plan.getH5MaxSub();
        ruleValidator.checkQuotaCap(userId, cap);
    }

    public void checkChannelPrefer(String userId, String channelPrefer) {
        String ch = RuleValidator.normalizeChannelPrefer(channelPrefer);
        if (!"sms".equals(ch)) {
            return;
        }
        UserVip plan = commerce.planOf(userId);
        if (!plan.isAllowSms()) {
            throw new ForbiddenException(40310, "current plan does not allow sms channel");
        }
    }

    /** 创建结构化条件订阅（{@code source="api"}）。 */
    @Transactional
    public AlertRule subscribe(String userId, String market, String symbol, String ruleType,
                               String conditionJson, Integer cooldownSec, String channelPrefer,
                               List<String> endpointIds) {
        String mkt = (market == null || market.isBlank()) ? "A_SHARE" : market.trim().toUpperCase(Locale.ROOT);
        if (!RuleValidator.ALLOWED_MARKETS.contains(mkt)) {
            throw new BadRequestException("unsupported market: " + mkt);
        }
        String code = validateSymbol(mkt, symbol);
        if ("A_SHARE".equals(mkt)) {
            checkSymbol(mkt, code);
        }
        String rt = ruleType == null ? "" : ruleType.trim().toUpperCase(Locale.ROOT);
        String canonical = ruleValidator.canonicalizeCondition(rt, conditionJson);

        rules.lockUser(userId);
        checkChannelPrefer(userId, channelPrefer);
        checkQuota(userId, "api");

        AlertRule r = new AlertRule();
        r.setUserId(userId);
        r.setMarket(mkt);
        r.setSymbol(code);
        r.setRuleType(rt);
        r.setCondition(canonical);
        r.setCooldownSec(cooldownSec != null && cooldownSec > 0 ? cooldownSec : 300);
        r.setStatus(1);
        r.setVersion(1L);
        r.setChannelPrefer(RuleValidator.normalizeChannelPrefer(channelPrefer));
        r.setSource("api");
        r.setSubscribeKey(UUID.randomUUID().toString());
        if (endpointIds != null) {
            r.setEndpointIds(endpointIds);
            ruleValidator.normalizeEndpoints(userId, r);
        }
        return ruleService.persistApiSubscribe(r);
    }

    @Transactional
    public void unsubscribeByKey(String userId, String subscribeKey) {
        AlertRule cur = findByKey(userId, subscribeKey);
        if (cur == null) {
            throw new NotFoundException("subscription not found");
        }
        ruleService.deactivate(cur);
    }

    @Transactional
    public void unsubscribeById(String userId, String ruleId) {
        AlertRule cur = rules.findById(ruleId);
        if (cur == null || !Objects.equals(cur.getUserId(), userId)) {
            throw new NotFoundException("subscription not found");
        }
        ruleService.deactivate(cur);
    }

    public AlertRule findByKey(String userId, String subscribeKey) {
        AlertRule cur = rules.findBySubscribeKey(subscribeKey);
        return cur != null && Objects.equals(cur.getUserId(), userId)
                ? ruleValidator.hydrateEndpoints(cur) : null;
    }

    public List<AlertRule> listApi(String userId) {
        return ruleValidator.hydrateEndpoints(rules.listActiveBySource(userId, "api"));
    }

    private static String validateSymbol(String market, String symbol) {
        if (symbol == null) {
            throw new BadRequestException("invalid symbol");
        }
        String code = symbol.trim();
        if (!SYMBOL_PATTERN.matcher(code).matches()) {
            throw new BadRequestException("invalid symbol");
        }
        if ("A_SHARE".equals(market) && !code.matches("\\d{6}")) {
            throw new BadRequestException("invalid symbol");
        }
        return code;
    }
}
