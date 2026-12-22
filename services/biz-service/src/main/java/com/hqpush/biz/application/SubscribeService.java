package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ArrayNode;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.AlertRuleMapper;
import com.hqpush.biz.domain.SymbolMetaMapper;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.UserVipMapper;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.util.Date;
import java.util.List;
import java.util.Locale;
import java.util.Objects;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;

/**
 * 订阅糖衣用例（docs/10 §3.2/§11.5）：subscribe API → alert_rule（source=api）。
 *
 * 配额口径（防绕过）：H5 与 API 共享总量 count(alert_rule status=1)；
 * API 新增要求 total+1 ≤ api_max_sub（H5 入口在 RuleService 校验 h5_max_sub）。
 * 免费套餐（allow_sms=0）拒绝 channelPrefer=sms。
 * symbol_meta 存在性校验（docs/10 §3.2 第 6 步，Step1 D10-1 补实现）。
 */
@Service
public class SubscribeService {

    private final AlertRuleMapper rules;
    private final UserVipMapper vip;
    private final SymbolMetaMapper symbolMeta;
    private final VipCache cache;
    private final RuleService ruleService;
    private final WebhookEndpointService endpointService;
    private final ObjectMapper om;
    private static final Set<String> ALLOWED_MARKETS = Set.of("A_SHARE", "HK", "US", "CRYPTO");
    private static final Pattern STOCK_CODE = Pattern.compile("^[A-Za-z0-9._-]{1,32}$");

    public SubscribeService(AlertRuleMapper rules, UserVipMapper vip, SymbolMetaMapper symbolMeta, VipCache cache) {
        this(rules, vip, symbolMeta, cache, new RuleService(rules, vip), new ObjectMapper());
    }

    public SubscribeService(AlertRuleMapper rules, UserVipMapper vip, SymbolMetaMapper symbolMeta,
                            VipCache cache, RuleService ruleService) {
        this(rules, vip, symbolMeta, cache, ruleService, new ObjectMapper());
    }

    public SubscribeService(AlertRuleMapper rules, UserVipMapper vip, SymbolMetaMapper symbolMeta,
                            VipCache cache, RuleService ruleService, ObjectMapper om) {
        this(rules, vip, symbolMeta, cache, ruleService, null, om);
    }

    @Autowired
    public SubscribeService(AlertRuleMapper rules, UserVipMapper vip, SymbolMetaMapper symbolMeta,
                            VipCache cache, RuleService ruleService,
                            WebhookEndpointService endpointService, ObjectMapper om) {
        this.rules = rules;
        this.vip = vip;
        this.symbolMeta = symbolMeta;
        this.cache = cache;
        this.ruleService = ruleService == null ? new RuleService(rules, vip) : ruleService;
        this.endpointService = endpointService;
        this.om = om == null ? new ObjectMapper() : om;
    }

    /** 标的存在性校验（symbol_meta 且 status=1 上市；docs/10 §3.2 第 6 步）。 */
    public void checkSymbol(String market, String symbol) {
        if (symbolMeta.countListed(market, symbol) == 0) {
            throw new BadRequestException("unknown symbol: " + market + " " + symbol);
        }
    }

    /** 套餐读取：无 user_vip 记录按 free 默认（docs/10 §3.1）。B22：优先 Redis 缓存（VipCache），
     *  未命中回源 PostgreSQL 并回填。 */
    public UserVip planOf(String userId) {
        String pt = cache.planType(userId);
        if (pt != null) {
            return VipCache.materialize(userId, pt);
        }
        UserVip v = vip.findByUserId(userId);
        if (v == null) {
            v = freePlan(userId);
        } else if (v.getExpireTime() != null && !v.getExpireTime().after(new Date())) {
            // expire_time 已过期：立即按 free 处理并回填缓存
            cache.set(userId, "free", null);
            v = freePlan(userId);
        } else {
            cache.set(userId, v.getPlanType(), v.getExpireTime()); // 回填缓存（TTL 5min）
        }
        return v;
    }

    private static UserVip freePlan(String userId) {
        UserVip v = new UserVip();
        v.setUserId(userId);
        v.setPlanType("free");
        v.setH5MaxSub(5);
        v.setApiMaxSub(20);
        v.setAllowSms(false);
        v.setChannelDefault("email");
        return v;
    }

    /** 配额：共享总量对齐本次入口的套餐上限（防 H5/API 叠加绕过）；统一复用 RuleService 配额校验。 */
    public void checkQuota(String userId, String entrySource) {
        UserVip p = planOf(userId);
        int cap = "api".equals(entrySource) ? p.getApiMaxSub() : p.getH5MaxSub();
        try {
            ruleService.checkQuota(userId, cap);
        } catch (RuleService.QuotaExceededException e) {
            throw new QuotaExceededException(e.getMessage());
        }
    }

    /** 渠道偏好校验：白名单（含 wecom）+ 免费套餐（allow_sms=0）拒绝 sms。 */
    public void checkChannelPrefer(String userId, String channelPrefer) {
        String ch = normalizeChannelPrefer(channelPrefer);
        if (!"sms".equals(ch)) {
            return;
        }
        UserVip p = planOf(userId);
        if (!p.isAllowSms()) {
            throw new SmsNotAllowedException("当前套餐不支持短信通道");
        }
    }

    /** 渠道偏好白名单规范化：补齐 wecom，非法渠道抛 400（SubscribeService 语义异常类型）。 */
    public static String normalizeChannelPrefer(String channelPrefer) {
        try {
            return RuleService.normalizeChannelPrefer(channelPrefer);
        } catch (RuleService.BadRequestException e) {
            throw new BadRequestException(e.getMessage());
        }
    }

    /** 股票代码白名单校验：全市场统一正则，A_SHARE 额外要求 6 位数字。 */
    private static String validateStockCode(String market, String stockCode) {
        if (stockCode == null) {
            throw new BadRequestException("invalid stockCode");
        }
        String code = stockCode.trim();
        if (!STOCK_CODE.matcher(code).matches()) {
            throw new BadRequestException("invalid stockCode");
        }
        if ("A_SHARE".equals(market) && !code.matches("\\d{6}")) {
            throw new BadRequestException("invalid stockCode");
        }
        return code;
    }

    /** 创建订阅：rise/fall 阈值（小数比例，0.05=5%）→ PCT_CHANGE 规则（direction 推导）。
     *  同时传入不同幅值的涨/跌阈值时用 INDICATOR/COMPOSITE any 表达，不再静默丢弃 fallThreshold。 */
    @Transactional
    public AlertRule subscribe(String userId, String stockCode, Double riseThreshold,
                               Double fallThreshold, String channelPrefer) {
        return subscribe(userId, stockCode, riseThreshold, fallThreshold, channelPrefer, null);
    }

    /** 创建订阅（可绑定规则级多端点 ID 列表）。 */
    @Transactional
    public AlertRule subscribe(String userId, String stockCode, Double riseThreshold,
                               Double fallThreshold, String channelPrefer, List<String> endpointIds) {
        String code = validateStockCode("A_SHARE", stockCode);
        checkSymbol("A_SHARE", code); // 存在性校验（docs/10 §3.2 第 6 步，D10-1）
        // 配额串行化：对 user 行 FOR UPDATE，同用户并发建规则请求串行化，修复 COUNT-INSERT 竞争
        rules.lockUser(userId);
        checkChannelPrefer(userId, channelPrefer);
        checkQuota(userId, "api");

        validateThreshold(riseThreshold, "riseThreshold");
        validateThreshold(fallThreshold, "fallThreshold");
        boolean hasRise = riseThreshold != null && riseThreshold != 0;
        boolean hasFall = fallThreshold != null && fallThreshold != 0;
        String ruleType;
        String condition;
        if (hasRise && hasFall) {
            double risePct = Math.abs(riseThreshold) * 100.0;
            double fallPct = Math.abs(fallThreshold) * 100.0;
            if (Math.abs(risePct - fallPct) < 1e-9) {
                ruleType = "PCT_CHANGE";
                ObjectNode c = om.createObjectNode();
                c.put("threshold", risePct);
                c.put("direction", "both");
                condition = c.toString();
            } else {
                ruleType = "INDICATOR";
                ObjectNode root = om.createObjectNode();
                root.put("indicator", "COMPOSITE");
                ArrayNode any = root.putArray("any");
                ObjectNode up = any.addObject();
                up.put("type", "PCT_CHANGE");
                up.put("threshold", risePct);
                up.put("direction", "up");
                ObjectNode down = any.addObject();
                down.put("type", "PCT_CHANGE");
                down.put("threshold", fallPct);
                down.put("direction", "down");
                condition = root.toString();
            }
        } else if (hasRise) {
            ruleType = "PCT_CHANGE";
            ObjectNode c = om.createObjectNode();
            c.put("threshold", Math.abs(riseThreshold) * 100.0);
            c.put("direction", "up");
            condition = c.toString();
        } else if (hasFall) {
            ruleType = "PCT_CHANGE";
            ObjectNode c = om.createObjectNode();
            c.put("threshold", Math.abs(fallThreshold) * 100.0);
            c.put("direction", "down");
            condition = c.toString();
        } else {
            ruleType = "PCT_CHANGE";
            ObjectNode c = om.createObjectNode();
            c.put("threshold", 3.0);
            c.put("direction", "both");
            condition = c.toString();
        }
        String canonical;
        try {
            canonical = RuleConditionValidator.canonicalize(ruleType, condition);
        } catch (IllegalArgumentException e) {
            throw new BadRequestException("invalid condition: " + e.getMessage());
        }

        AlertRule r = new AlertRule();
        r.setUserId(userId);
        r.setMarket("A_SHARE");
        r.setSymbol(code);
        r.setRuleType(ruleType);
        r.setCondition(canonical);
        r.setCooldownSec(300); // 订阅类默认 5 分钟防抖（docs/10 §4.3）
        r.setStatus(1);
        r.setVersion(1);
        r.setChannelPrefer(normalizeChannelPrefer(channelPrefer));
        r.setSource("api");
        r.setSubscribeKey(UUID.randomUUID().toString());
        applyEndpoints(userId, r, endpointIds);
        return ruleService.persistApiSubscribe(r);
    }

    private static void validateThreshold(Double v, String field) {
        if (v == null) {
            return;
        }
        if (!Double.isFinite(v) || Math.abs(v) > 1.0) {
            throw new BadRequestException(field + " must be a finite ratio in [-1, 1]");
        }
    }

    /** 结构化条件订阅（docs/14 P1-4）：开放面与前端共用全量条件 + COMPOSITE 组合条件，经 RuleConditionValidator 规范化。 */
    @Transactional
    public AlertRule subscribeCondition(String userId, String market, String stockCode, String ruleType,
                                        String conditionJson, Integer cooldownSec, String channelPrefer) {
        return subscribeCondition(userId, market, stockCode, ruleType, conditionJson, cooldownSec, channelPrefer, null);
    }

    /** 结构化条件订阅（可绑定规则级多端点 ID 列表）。 */
    @Transactional
    public AlertRule subscribeCondition(String userId, String market, String stockCode, String ruleType,
                                        String conditionJson, Integer cooldownSec, String channelPrefer,
                                        List<String> endpointIds) {
        String mkt = (market == null || market.isBlank()) ? "A_SHARE" : market.trim().toUpperCase(Locale.ROOT);
        if (!ALLOWED_MARKETS.contains(mkt)) {
            throw new BadRequestException("unsupported market: " + mkt);
        }
        String code = validateStockCode(mkt, stockCode);
        if ("A_SHARE".equals(mkt)) {
            checkSymbol(mkt, code);
        }
        String canonical;
        try {
            canonical = RuleConditionValidator.canonicalize(ruleType, conditionJson);
        } catch (IllegalArgumentException e) {
            throw new BadRequestException("invalid condition: " + e.getMessage());
        }
        rules.lockUser(userId);
        checkChannelPrefer(userId, channelPrefer);
        checkQuota(userId, "api");

        AlertRule r = new AlertRule();
        r.setUserId(userId);
        r.setMarket(mkt);
        r.setSymbol(code);
        r.setRuleType(ruleType);
        r.setCondition(canonical);
        r.setCooldownSec(cooldownSec != null && cooldownSec > 0 ? cooldownSec : 300);
        r.setStatus(1);
        r.setVersion(1);
        r.setChannelPrefer(normalizeChannelPrefer(channelPrefer));
        r.setSource("api");
        r.setSubscribeKey(UUID.randomUUID().toString());
        applyEndpoints(userId, r, endpointIds);
        return ruleService.persistApiSubscribe(r);
    }

    private void applyEndpoints(String userId, AlertRule r, List<String> endpointIds) {
        if (endpointIds == null) {
            return;
        }
        r.setEndpointIds(endpointIds);
        try {
            ruleService.normalizeEndpoints(userId, r, endpointService);
        } catch (RuleService.BadRequestException e) {
            throw new BadRequestException(e.getMessage());
        }
    }

    /** 退订：按 subscribeKey 停用（规则保留审计，status=0 + bcast 撤销）。 */
    @Transactional
    public void unsubscribeByKey(String userId, String subscribeKey) {
        AlertRule cur = findByKey(userId, subscribeKey);
        if (cur == null) {
            throw new NotFoundException("subscription not found");
        }
        ruleService.deactivate(cur);
    }

    /** 退订（按规则 ID，限本人）：停用 + bcast 撤销（B17 补齐 Branch 11 缺失实现）。 */
    @Transactional
    public void unsubscribeById(String userId, String ruleId) {
        AlertRule cur = rules.findById(ruleId);
        if (cur == null || !Objects.equals(cur.getUserId(), userId)) {
            throw new NotFoundException("subscription not found");
        }
        ruleService.deactivate(cur);
    }

    /** 按 subscribeKey 查询本人订阅（含归属校验；不存在/非本人返回 null）。 */
    public AlertRule findByKey(String userId, String subscribeKey) {
        AlertRule cur = rules.findBySubscribeKey(subscribeKey);
        return cur != null && Objects.equals(cur.getUserId(), userId) ? cur : null;
    }

    /** API 订阅列表（source=api）。 */
    public List<AlertRule> listApi(String userId) {
        return rules.listActiveBySource(userId, "api");
    }

    public static class QuotaExceededException extends RuntimeException {
        public QuotaExceededException(String msg) { super(msg); }
    }

    public static class SmsNotAllowedException extends RuntimeException {
        public SmsNotAllowedException(String msg) { super(msg); }
    }

    public static class BadRequestException extends RuntimeException {
        public BadRequestException(String msg) { super(msg); }
    }

    public static class NotFoundException extends RuntimeException {
        public NotFoundException(String msg) { super(msg); }
    }
}
