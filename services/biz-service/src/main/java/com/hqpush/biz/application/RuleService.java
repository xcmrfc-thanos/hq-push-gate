package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.application.exception.QuotaExceededException;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.infrastructure.outbox.OutboxWriter;
import com.hqpush.biz.infrastructure.persistence.AlertRuleMapper;
import com.hqpush.biz.infrastructure.persistence.PgArrays;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;

/**
 * 预警规则生命周期服务：CRUD、批量启停与事务发件箱（{@link OutboxWriter}）同步写入。
 *
 * <p>条件与配额校验委托 {@link RuleValidator}，即时试算由 {@link RuleDryRunService} 承载；
 * {@link #batchUpdateStatus} 合并为单次用户行锁、单次 VIP/活跃计数加载与批量 SELECT/UPDATE/Outbox INSERT。</p>
 */
@Service
public class RuleService {

    private static final int MAX_BATCH_STATUS_IDS = 50;

    private final AlertRuleMapper mapper;
    private final RuleValidator validator;
    private final OutboxWriter outboxWriter;

    public RuleService(AlertRuleMapper mapper, RuleValidator validator, OutboxWriter outboxWriter) {
        this.mapper = mapper;
        this.validator = validator;
        this.outboxWriter = outboxWriter;
    }

    public List<AlertRule> list(String userId, int limit, int offset) {
        int safeLimit = Math.min(Math.max(limit, 1), 500);
        int safeOffset = Math.max(offset, 0);
        return validator.hydrateEndpoints(mapper.listByUserPaged(userId, safeLimit, safeOffset));
    }

    public AlertRule get(String userId, String id) {
        AlertRule rule = mapper.findById(id);
        if (rule == null || !Objects.equals(rule.getUserId(), userId)) {
            throw new NotFoundException("rule not found");
        }
        return validator.hydrateEndpoints(rule);
    }

    @Transactional
    public AlertRule create(String userId, AlertRule in) {
        validator.validateRule(in);
        UserVip vip = validator.effectiveVip(userId);
        validator.checkChannelPermission(vip, in.getChannelPrefer());
        validator.normalizeEndpoints(userId, in);
        mapper.lockUser(userId);
        validator.checkQuota(vip, userId, "h5");
        in.setUserId(userId);
        if (in.getCooldownSec() <= 0) {
            in.setCooldownSec(60);
        }
        in.setStatus(1);
        in.setVersion(1L);
        in.setSource("h5");
        mapper.insert(in);
        outboxWriter.writeRuleUpsert(in);
        return validator.hydrateEndpoints(in);
    }

    @Transactional
    public AlertRule update(String userId, String id, AlertRule in) {
        AlertRule cur = get(userId, id);
        if (in.getMarket() != null && !in.getMarket().isBlank()
                && !cur.getMarket().equalsIgnoreCase(in.getMarket().trim())) {
            throw new BadRequestException("cannot change market on existing rule");
        }
        if (in.getSymbol() != null && !in.getSymbol().isBlank()
                && !cur.getSymbol().equals(in.getSymbol().trim())) {
            throw new BadRequestException("cannot change symbol on existing rule");
        }
        in.setMarket(cur.getMarket());
        in.setSymbol(cur.getSymbol());
        if (in.getRuleType() == null || in.getRuleType().isBlank()) {
            in.setRuleType(cur.getRuleType());
        }
        if (in.getCondition() == null || in.getCondition().isBlank()) {
            in.setCondition(cur.getCondition());
        }
        boolean endpointsProvided = in.getEndpointIds() != null;
        validator.validateRule(in);
        if (in.getChannelPrefer() != null) {
            validator.checkChannelPermission(userId, in.getChannelPrefer());
        }
        if (endpointsProvided) {
            validator.normalizeEndpoints(userId, in);
        }
        cur.setRuleType(in.getRuleType());
        cur.setCondition(in.getCondition());
        cur.setCooldownSec(in.getCooldownSec() > 0 ? in.getCooldownSec() : cur.getCooldownSec());
        if (in.getChannelPrefer() != null) {
            cur.setChannelPrefer(in.getChannelPrefer());
        }
        if (endpointsProvided) {
            cur.setEndpointIdsJson(in.getEndpointIdsJson());
            cur.setEndpointIds(in.getEndpointIds());
        }
        Long newVersion = mapper.updateReturningVersion(cur);
        if (newVersion == null) {
            throw new NotFoundException("rule not found");
        }
        cur.setVersion(newVersion);
        if (cur.getStatus() == 1) {
            outboxWriter.writeRuleUpsert(cur);
        } else {
            outboxWriter.writeRuleDelete(cur);
        }
        return validator.hydrateEndpoints(cur);
    }

    /** 切换单条规则状态：仅在 {@code 0 -> 1} 激活时校验配额并区分 {@code source=api|h5}，避免幂等启用误拦截。 */
    @Transactional
    public AlertRule updateStatus(String userId, String id, int status) {
        AlertRule cur = get(userId, id);
        int next = status == 1 ? 1 : 0;
        if (cur.getStatus() == 0 && next == 1) {
            mapper.lockUser(userId);
            String source = (cur.getSource() == null || cur.getSource().isBlank())
                    ? "h5" : cur.getSource().trim().toLowerCase(Locale.ROOT);
            validator.checkQuota(userId, source);
        }
        Long newVersion = mapper.updateStatus(id, userId, next);
        if (newVersion == null) {
            throw new NotFoundException("rule not found");
        }
        cur.setStatus(next);
        cur.setVersion(newVersion);
        if (next == 1) {
            outboxWriter.writeRuleUpsert(cur);
        } else {
            outboxWriter.writeRuleDelete(cur);
        }
        return validator.hydrateEndpoints(cur);
    }

    /** 批量启停规则：1 次用户行锁 + 1 次批量查询 + 1 次 VIP/活跃数校验 + 1 次批量更新 + 1 次批量 Outbox 写入。 */
    @Transactional
    public List<AlertRule> batchUpdateStatus(String userId, List<String> ids, int status) {
        if (status != 0 && status != 1) {
            throw new BadRequestException("status must be 0 or 1");
        }
        if (ids == null || ids.isEmpty()) {
            throw new BadRequestException("ids required");
        }
        if (ids.size() > MAX_BATCH_STATUS_IDS) {
            throw new BadRequestException("ids exceeds max " + MAX_BATCH_STATUS_IDS);
        }
        LinkedHashSet<String> unique = new LinkedHashSet<>();
        for (String raw : ids) {
            if (raw == null || raw.isBlank()) {
                throw new BadRequestException("ids contains blank id");
            }
            String trimmed = raw.trim();
            if (trimmed.length() > 64) {
                throw new BadRequestException("rule id too long");
            }
            unique.add(trimmed);
        }
        List<String> orderedIds = new ArrayList<>(unique);
        String pgIds = PgArrays.toTextArray(orderedIds);

        mapper.lockUser(userId);
        List<AlertRule> found = mapper.findByIdsAndUser(userId, pgIds);
        List<AlertRule> orderedExisting = reorderOrThrow(orderedIds, found);

        if (status == 1) {
            boolean needsActivation = false;
            for (AlertRule cur : orderedExisting) {
                if (cur.getStatus() == 0) {
                    needsActivation = true;
                    break;
                }
            }
            if (needsActivation) {
                UserVip vip = validator.effectiveVip(userId);
                int projectedActive = mapper.countActiveByUser(userId);
                for (AlertRule cur : orderedExisting) {
                    if (cur.getStatus() == 0) {
                        String source = (cur.getSource() == null || cur.getSource().isBlank())
                                ? "h5" : cur.getSource().trim().toLowerCase(Locale.ROOT);
                        int cap = RuleValidator.quotaCap(vip, source);
                        if (projectedActive + 1 > cap) {
                            throw new QuotaExceededException("subscription quota exceeded");
                        }
                        projectedActive++;
                    }
                }
            }
        }

        List<AlertRule> updatedRows = mapper.batchUpdateStatus(userId, pgIds, status);
        List<AlertRule> orderedUpdated = reorderOrThrow(orderedIds, updatedRows);
        outboxWriter.writeRuleStatusBatch(orderedUpdated, status == 1);
        return validator.hydrateEndpoints(orderedUpdated);
    }

    private static List<AlertRule> reorderOrThrow(List<String> orderedIds, List<AlertRule> rows) {
        if (rows == null || rows.size() != orderedIds.size()) {
            throw new NotFoundException("rule not found");
        }
        Map<String, AlertRule> byId = new HashMap<>(rows.size() * 2);
        for (AlertRule r : rows) {
            if (r != null && r.getId() != null) {
                byId.put(r.getId(), r);
            }
        }
        List<AlertRule> out = new ArrayList<>(orderedIds.size());
        for (String id : orderedIds) {
            AlertRule r = byId.get(id);
            if (r == null) {
                throw new NotFoundException("rule not found");
            }
            out.add(r);
        }
        return out;
    }

    @Transactional
    public void delete(String userId, String id) {
        AlertRule cur = get(userId, id);
        Long deletedVersion = mapper.deleteReturningVersion(id, userId);
        if (deletedVersion == null) {
            throw new NotFoundException("rule not found");
        }
        cur.setVersion(deletedVersion + 1L);
        outboxWriter.writeRuleDelete(cur);
    }

    /** 持久化 API 订阅规则并写入 {@code RULE_UPSERT} Outbox（供 {@link SubscribeService} 复用）。 */
    @Transactional
    public AlertRule persistApiSubscribe(AlertRule rule) {
        if (rule.getVersion() <= 0) {
            rule.setVersion(1L);
        }
        if (rule.getStatus() == 0) {
            rule.setStatus(1);
        }
        mapper.insertSubscribe(rule);
        outboxWriter.writeRuleUpsert(rule);
        return validator.hydrateEndpoints(rule);
    }

    /** 停用指定规则并写入 {@code RULE_DELETE} Outbox。 */
    @Transactional
    public AlertRule deactivate(AlertRule cur) {
        Long newVersion = mapper.updateStatus(cur.getId(), cur.getUserId(), 0);
        if (newVersion == null) {
            throw new NotFoundException("rule not found");
        }
        cur.setStatus(0);
        cur.setVersion(newVersion);
        outboxWriter.writeRuleDelete(cur);
        return validator.hydrateEndpoints(cur);
    }
}
