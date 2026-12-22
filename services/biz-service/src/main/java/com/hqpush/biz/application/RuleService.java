package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.AlertRuleMapper;
import com.hqpush.biz.domain.OutboxEvent;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.UserVipMapper;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.util.Date;
import java.util.List;
import java.util.Objects;
import java.util.Set;

/**
 * 预警规则用例：CRUD 与 outbox 写入同事务（docs/08 §7.2：规则广播过大 -> RuleMsg 不带 user_ids）。
 * rule_bcast 由 outbox-publisher 异步发布，biz-service 不直接发 Kafka。
 */
@Service
public class RuleService {

    private final AlertRuleMapper mapper;
    private final UserVipMapper vip;
    private final ObjectMapper om = new ObjectMapper();
    private static final Set<String> ALLOWED_MARKETS = Set.of("A_SHARE", "HK", "US", "CRYPTO");

    public RuleService(AlertRuleMapper mapper, UserVipMapper vip) {
        this.mapper = mapper;
        this.vip = vip;
    }

    /** H5 入口配额（docs/10 §3.2）：共享总量+1 ≤ h5_max_sub（防 H5/API 叠加绕过）。 */
    private void checkH5Quota(String userId) {
        UserVip p = vip.findByUserId(userId);
        boolean expired = p == null || (p.getExpireTime() != null && !p.getExpireTime().after(new Date()));
        int h5Max = expired ? 5 : p.getH5MaxSub();
        int total = mapper.countActiveByUser(userId);
        if (total + 1 > h5Max) {
            throw new QuotaExceededException("超出当前套餐最大订阅数量");
        }
    }

    public List<AlertRule> list(String userId) {
        return mapper.listByUser(userId);
    }

    public AlertRule get(String userId, String id) {
        AlertRule rule = mapper.findById(id);
        if (rule == null || !Objects.equals(rule.getUserId(), userId)) {
            throw new NotFoundException("rule not found");
        }
        return rule;
    }

    @Transactional
    public AlertRule create(String userId, AlertRule in) {
        validate(in);
        mapper.lockUser(userId); // 对 user 行加 FOR UPDATE，同用户并发建规则串行化（修复配额竞争）
        checkH5Quota(userId);
        // id 由 PostgreSQL uuidv7() 默认值回填
        in.setUserId(userId);
        if (in.getCooldownSec() <= 0) {
            in.setCooldownSec(60);
        }
        in.setStatus(1);
        in.setVersion(1L);
        mapper.insert(in); // useGeneratedKeys=true，insert 后 in.getId() 有值
        outbox(in.getId(), "RULE_UPSERT", in);
        return in;
    }

    @Transactional
    public AlertRule update(String userId, String id, AlertRule in) {
        AlertRule cur = get(userId, id);
        if (in.getRuleType() == null || in.getRuleType().isBlank()) {
            in.setRuleType(cur.getRuleType());
        }
        if (in.getMarket() == null || in.getMarket().isBlank()) {
            in.setMarket(cur.getMarket());
        }
        if (in.getSymbol() == null || in.getSymbol().isBlank()) {
            in.setSymbol(cur.getSymbol());
        }
        if (in.getCondition() == null || in.getCondition().isBlank()) {
            in.setCondition(cur.getCondition());
        }
        validate(in);
        cur.setMarket(in.getMarket());
        cur.setSymbol(in.getSymbol());
        cur.setRuleType(in.getRuleType());
        cur.setCondition(in.getCondition());
        cur.setCooldownSec(in.getCooldownSec() > 0 ? in.getCooldownSec() : cur.getCooldownSec());
        Long newVersion = mapper.updateReturningVersion(cur);
        if (newVersion == null) {
            throw new NotFoundException("rule not found");
        }
        cur.setVersion(newVersion);
        // 停用态规则被编辑后仍必须保持撤销语义，禁止发 RULE_UPSERT 误激活 Flink 规则。
        outbox(id, cur.getStatus() == 1 ? "RULE_UPSERT" : "RULE_DELETE", cur);
        return cur;
    }

    @Transactional
    public AlertRule updateStatus(String userId, String id, int status) {
        AlertRule cur = get(userId, id);
        int next = status == 1 ? 1 : 0;
        if (next == 1) {
            mapper.lockUser(userId);
            checkH5Quota(userId);
        }
        Long newVersion = mapper.updateStatus(id, userId, next);
        if (newVersion == null) {
            throw new NotFoundException("rule not found");
        }
        cur.setStatus(next);
        cur.setVersion(newVersion);
        outbox(id, next == 0 ? "RULE_DELETE" : "RULE_UPSERT", cur);
        return cur;
    }

    @Transactional
    public void delete(String userId, String id) {
        AlertRule cur = get(userId, id);
        Long deletedVersion = mapper.deleteReturningVersion(id, userId);
        if (deletedVersion == null) {
            throw new NotFoundException("rule not found");
        }
        cur.setVersion(deletedVersion + 1);
        outbox(id, "RULE_DELETE", cur);
    }

    private void validate(AlertRule in) {
        if (in.getCondition() == null || in.getCondition().isBlank()) {
            throw new BadRequestException("condition required");
        }
        if (in.getMarket() == null || in.getSymbol() == null) {
            throw new BadRequestException("market/symbol required");
        }
        String market = in.getMarket().trim().toUpperCase(java.util.Locale.ROOT);
        if (!ALLOWED_MARKETS.contains(market)) {
            throw new BadRequestException("unsupported market: " + in.getMarket());
        }
        in.setMarket(market);
        if (in.getRuleType() != null) {
            in.setRuleType(in.getRuleType().trim().toUpperCase(java.util.Locale.ROOT));
        }
        // ADR-042：条件 schema 校验 + 规范化（畸形 400 拒绝；canonical 形态入库并经 outbox 下发）
        try {
            in.setCondition(RuleConditionValidator.canonicalize(in.getRuleType(), in.getCondition()));
        } catch (IllegalArgumentException e) {
            throw new BadRequestException("invalid condition: " + e.getMessage());
        }
    }

    /** outbox payload 与 RuleMsg 公共契约对齐；id 由 uuidv7() 回填，不再手传。 */
    private void outbox(String ruleId, String eventType, AlertRule rule) {
        ObjectNode payload = om.createObjectNode()
                .put("ruleId", ruleId)
                .put("version", rule.getVersion())
                .put("op", eventType.equals("RULE_DELETE") ? "DELETE" : "UPSERT")
                .put("market", rule.getMarket())
                .put("symbol", rule.getSymbol())
                .put("ruleType", rule.getRuleType())
                .put("condition", rule.getCondition())
                .put("cooldownSec", rule.getCooldownSec());
        OutboxEvent e = new OutboxEvent();
        // id 不设置，由 uuidv7() 回填
        e.setAggregateId(ruleId);
        e.setEventType(eventType);
        e.setEventKey("rule:" + ruleId + ":v" + rule.getVersion());
        e.setPayload(payload.toString());
        mapper.insertOutbox(e);
    }

    public static class NotFoundException extends RuntimeException {
        public NotFoundException(String msg) { super(msg); }
    }

    public static class BadRequestException extends RuntimeException {
        public BadRequestException(String msg) { super(msg); }
    }

    /** 配额超限（docs/10 §3.2：共享总量 +1 > h5_max_sub）。 */
    public static class QuotaExceededException extends RuntimeException {
        public QuotaExceededException(String msg) { super(msg); }
    }
}
