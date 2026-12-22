package com.hqpush.biz.application;

import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.OutboxEvent;
import com.hqpush.biz.domain.SymbolMetaMapper;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.UserVipMapper;
import com.hqpush.biz.domain.AlertRuleMapper;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.util.Date;
import java.util.List;
import java.util.Locale;
import java.util.Objects;
import java.util.Set;
import java.util.UUID;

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
    private static final Set<String> ALLOWED_MARKETS = Set.of("A_SHARE", "HK", "US", "CRYPTO");

    public SubscribeService(AlertRuleMapper rules, UserVipMapper vip, SymbolMetaMapper symbolMeta, VipCache cache) {
        this.rules = rules;
        this.vip = vip;
        this.symbolMeta = symbolMeta;
        this.cache = cache;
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

    /** 配额：共享总量对齐本次入口的套餐上限（防 H5/API 叠加绕过）。 */
    public void checkQuota(String userId, String entrySource) {
        UserVip p = planOf(userId);
        int cap = "api".equals(entrySource) ? p.getApiMaxSub() : p.getH5MaxSub();
        int total = vip.countActiveByUser(userId);
        if (total + 1 > cap) {
            throw new QuotaExceededException("超出当前套餐最大订阅数量");
        }
    }

    /** 渠道偏好校验：免费套餐（allow_sms=0）拒绝 sms。 */
    public void checkChannelPrefer(String userId, String channelPrefer) {
        if (!"sms".equals(channelPrefer)) {
            return;
        }
        UserVip p = planOf(userId);
        if (!p.isAllowSms()) {
            throw new SmsNotAllowedException("当前套餐不支持短信通道");
        }
    }

    /** 创建订阅：rise/fall 阈值（小数比例，0.05=5%）→ PCT_CHANGE 规则（direction 推导）。
     *  同时传入不同幅值的涨/跌阈值时用 INDICATOR/COMPOSITE any 表达，不再静默丢弃 fallThreshold。 */
    @Transactional
    public AlertRule subscribe(String userId, String stockCode, Double riseThreshold,
                               Double fallThreshold, String channelPrefer) {
        if (stockCode == null || !stockCode.matches("\\d{6}")) {
            throw new BadRequestException("invalid stockCode");
        }
        checkSymbol("A_SHARE", stockCode); // 存在性校验（docs/10 §3.2 第 6 步，D10-1）
        // 配额串行化：对 user 行 FOR UPDATE，同用户并发建规则请求串行化，修复 COUNT-then-INSERT 竞争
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
                condition = "{\"threshold\":" + risePct + ",\"direction\":\"both\"}";
            } else {
                ruleType = "INDICATOR";
                condition = "{\"indicator\":\"COMPOSITE\",\"any\":["
                        + "{\"type\":\"PCT_CHANGE\",\"threshold\":" + risePct + ",\"direction\":\"up\"},"
                        + "{\"type\":\"PCT_CHANGE\",\"threshold\":" + fallPct + ",\"direction\":\"down\"}]}";
            }
        } else if (hasRise) {
            ruleType = "PCT_CHANGE";
            condition = "{\"threshold\":" + Math.abs(riseThreshold) * 100.0 + ",\"direction\":\"up\"}";
        } else if (hasFall) {
            ruleType = "PCT_CHANGE";
            condition = "{\"threshold\":" + Math.abs(fallThreshold) * 100.0 + ",\"direction\":\"down\"}";
        } else {
            ruleType = "PCT_CHANGE";
            condition = "{\"threshold\":3.0,\"direction\":\"both\"}";
        }
        String canonical;
        try {
            canonical = RuleConditionValidator.canonicalize(ruleType, condition);
        } catch (IllegalArgumentException e) {
            throw new BadRequestException("invalid condition: " + e.getMessage());
        }

        AlertRule r = new AlertRule();
        // id 由 PostgreSQL uuidv7() 默认值回填
        r.setUserId(userId);
        r.setMarket("A_SHARE");
        r.setSymbol(stockCode);
        r.setRuleType(ruleType);
        r.setCondition(canonical);
        r.setCooldownSec(300); // 订阅类默认 5 分钟防抖（docs/10 §4.3）
        r.setStatus(1);
        r.setVersion(1);
        r.setChannelPrefer(normalizeChannelPrefer(channelPrefer));
        r.setSource("api");
        r.setSubscribeKey(UUID.randomUUID().toString());
        rules.insertSubscribe(r);
        outboxUpsert(r);
        return r;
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
        String mkt = (market == null || market.isBlank()) ? "A_SHARE" : market.trim().toUpperCase(Locale.ROOT);
        if (!ALLOWED_MARKETS.contains(mkt)) {
            throw new BadRequestException("unsupported market: " + mkt);
        }
        if (stockCode == null || stockCode.isBlank()) {
            throw new BadRequestException("invalid stockCode");
        }
        if ("A_SHARE".equals(mkt)) {
            if (!stockCode.matches("\\d{6}")) {
                throw new BadRequestException("invalid stockCode");
            }
            checkSymbol(mkt, stockCode);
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
        r.setSymbol(stockCode.trim());
        r.setRuleType(ruleType);
        r.setCondition(canonical);
        r.setCooldownSec(cooldownSec != null && cooldownSec > 0 ? cooldownSec : 300);
        r.setStatus(1);
        r.setVersion(1);
        r.setChannelPrefer(normalizeChannelPrefer(channelPrefer));
        r.setSource("api");
        r.setSubscribeKey(UUID.randomUUID().toString());
        rules.insertSubscribe(r);
        outboxUpsert(r);
        return r;
    }

    private static String normalizeChannelPrefer(String channelPrefer) {
        if (channelPrefer == null) {
            return null;
        }
        return switch (channelPrefer.trim().toLowerCase()) {
            case "sms", "email", "dd", "feishu", "webhook" -> channelPrefer.trim().toLowerCase();
            default -> null;
        };
    }

    /** 退订：按 subscribeKey 停用（规则保留审计，status=0 + bcast 撤销）。 */
    @Transactional
    public boolean unsubscribe(String userId, String subscribeKey) {
        AlertRule cur = rules.findBySubscribeKey(subscribeKey);
        if (cur == null || !Objects.equals(cur.getUserId(), userId)) {
            throw new NotFoundException("subscription not found");
        }
        Long newVersion = rules.updateStatus(cur.getId(), userId, 0);
        if (newVersion != null) {
            cur.setVersion(newVersion - 1);
        }
        outboxDelete(cur);
        return true;
    }

    /** 订阅列表（source=api，投影订阅语义字段）。 */
    public List<AlertRule> list(String userId) {
        return rules.listActiveBySource(userId, "api");
    }

    /** 按 subscribeKey 查询本人订阅（含归属校验；不存在/非本人返回 null）。 */
    public AlertRule findByKey(String userId, String subscribeKey) {
        AlertRule cur = rules.findBySubscribeKey(subscribeKey);
        return cur != null && Objects.equals(cur.getUserId(), userId) ? cur : null;
    }

    /** 退订（按 subscribeKey）：归属校验后停用 + bcast 撤销。 */
    @Transactional
    public void unsubscribeByKey(String userId, String subscribeKey) {
        AlertRule cur = findByKey(userId, subscribeKey);
        if (cur == null) {
            throw new NotFoundException("subscription not found");
        }
        unsubscribeById(userId, cur.getId());
    }

    /** 退订（按规则 ID，限本人）：停用 + bcast 撤销（B17 补齐 Branch 11 缺失实现）。 */
    @Transactional
    public void unsubscribeById(String userId, String ruleId) {
        AlertRule cur = rules.findById(ruleId);
        if (cur == null || !Objects.equals(cur.getUserId(), userId)) {
            throw new NotFoundException("subscription not found");
        }
        Long newVersion = rules.updateStatus(cur.getId(), userId, 0);
        if (newVersion != null) {
            cur.setVersion(newVersion - 1);
        }
        outboxDelete(cur);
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

    /** outbox payload 与 RuleMsg 公共契约对齐；id 由 uuidv7() 回填，不传 outboxId。 */
    private OutboxEvent outbox(String ruleId, String eventType, AlertRule rule) {
        OutboxEvent e = new OutboxEvent();
        // id 不设置，insertOutbox useGeneratedKeys=true 回填
        e.setAggregateId(ruleId);
        e.setEventType(eventType);
        e.setEventKey("rule:" + ruleId + ":v" + rule.getVersion());
        e.setPayload("{\"ruleId\":\"" + ruleId + "\""
                + ",\"version\":" + rule.getVersion()
                + ",\"op\":\"" + (eventType.equals("RULE_DELETE") ? "DELETE" : "UPSERT")
                + "\",\"market\":\"" + rule.getMarket()
                + "\",\"symbol\":\"" + rule.getSymbol()
                + "\",\"ruleType\":\"" + rule.getRuleType()
                + "\",\"condition\":" + jsonQuote(rule.getCondition())
                + ",\"cooldownSec\":" + rule.getCooldownSec() + "}");
        return e;
    }

    private String jsonQuote(String s) {
        return "\"" + s.replace("\\", "\\\\").replace("\"", "\\\"") + "\"";
    }

    private void outboxUpsert(AlertRule r) {
        // id 由 uuidv7() 回填，不再传 maxOutboxId+1
        rules.insertOutbox(outbox(r.getId(), "RULE_UPSERT", r));
    }

    private void outboxDelete(AlertRule r) {
        long newVersion = r.getVersion() + 1;
        OutboxEvent e = new OutboxEvent();
        // id 不设置，uuidv7() 回填
        e.setAggregateId(r.getId());
        e.setEventType("RULE_DELETE");
        e.setEventKey("rule:" + r.getId() + ":v" + newVersion);
        e.setPayload("{\"ruleId\":\"" + r.getId() + "\""
                + ",\"version\":" + newVersion
                + ",\"op\":\"DELETE\""
                + ",\"market\":\"" + r.getMarket()
                + "\",\"symbol\":\"" + r.getSymbol()
                + "\",\"ruleType\":\"" + r.getRuleType()
                + "\",\"condition\":" + jsonQuote(r.getCondition())
                + ",\"cooldownSec\":" + r.getCooldownSec() + "}");
        rules.insertOutbox(e);
    }
}
