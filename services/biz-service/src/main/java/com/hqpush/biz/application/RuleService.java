package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.AlertRuleMapper;
import com.hqpush.biz.domain.OutboxEvent;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.domain.UserVipMapper;
import com.hqpush.biz.domain.WebhookEndpoint;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.util.ArrayList;
import java.util.Date;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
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
    private final WebhookEndpointService endpointService;
    private final ObjectMapper om;
    private final QuoteService quoteService;
    private static final Set<String> ALLOWED_MARKETS = Set.of("A_SHARE", "HK", "US", "CRYPTO");
    private static final Set<String> ALLOWED_CHANNELS = Set.of("sms", "email", "dd", "feishu", "wecom", "webhook");
    private static final int MAX_BATCH_STATUS_IDS = 50;

    public RuleService(AlertRuleMapper mapper, UserVipMapper vip) {
        this(mapper, vip, null, new ObjectMapper(), null);
    }

    public RuleService(AlertRuleMapper mapper, UserVipMapper vip, ObjectMapper om) {
        this(mapper, vip, null, om, null);
    }

    public RuleService(AlertRuleMapper mapper, UserVipMapper vip, WebhookEndpointService endpointService) {
        this(mapper, vip, endpointService, new ObjectMapper(), null);
    }

    public RuleService(AlertRuleMapper mapper, UserVipMapper vip,
                       WebhookEndpointService endpointService, ObjectMapper om) {
        this(mapper, vip, endpointService, om, null);
    }

    @Autowired
    public RuleService(AlertRuleMapper mapper, UserVipMapper vip,
                       WebhookEndpointService endpointService, ObjectMapper om, QuoteService quoteService) {
        this.mapper = mapper;
        this.vip = vip;
        this.endpointService = endpointService;
        this.om = om == null ? new ObjectMapper() : om;
        this.quoteService = quoteService;
    }

    /** H5 入口配额（docs/10 §3.2）：共享总量+1 ≤ h5_max_sub（防 H5/API 叠加绕过）。 */
    private void checkH5Quota(String userId) {
        checkQuota(userId, "h5");
    }

    /** 统一配额校验（H5/API 共享总量 count(alert_rule status=1)）。 */
    public void checkQuota(String userId, String entrySource) {
        UserVip p = vip.findByUserId(userId);
        boolean expired = p == null || (p.getExpireTime() != null && !p.getExpireTime().after(new Date()));
        int cap;
        if (expired) {
            cap = "api".equals(entrySource) ? 20 : 5;
        } else {
            cap = "api".equals(entrySource) ? p.getApiMaxSub() : p.getH5MaxSub();
        }
        checkQuota(userId, cap);
    }

    /** 按给定上限校验共享总量（SubscribeService 结合 VipCache 套餐快照复用）。 */
    public void checkQuota(String userId, int cap) {
        int total = mapper.countActiveByUser(userId);
        if (total + 1 > cap) {
            throw new QuotaExceededException("超出当前套餐最大订阅数量");
        }
    }

    public List<AlertRule> list(String userId) {
        return mapper.listByUser(userId);
    }

    /** 分页列表（保留 list(userId) 兼容旧调用）。 */
    public List<AlertRule> list(String userId, int limit, int offset) {
        int safeLimit = Math.min(Math.max(limit, 1), 500);
        int safeOffset = Math.max(offset, 0);
        return mapper.listByUserPaged(userId, safeLimit, safeOffset);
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
        normalizeEndpoints(userId, in);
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
        boolean endpointsProvided = in.getEndpointIds() != null || in.getEndpointIdsJson() != null;
        validate(in);
        if (endpointsProvided) {
            normalizeEndpoints(userId, in);
        }
        cur.setMarket(in.getMarket());
        cur.setSymbol(in.getSymbol());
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

    /** 批量启停规则（ids 去重、单次上限 50、同事务逐条写 Outbox）。 */
    @Transactional
    public List<AlertRule> batchUpdateStatus(String userId, List<String> ids, int status) {
        if (status != 0 && status != 1) {
            throw new BadRequestException("status must be 0 or 1");
        }
        if (ids == null || ids.isEmpty()) {
            throw new BadRequestException("ids required");
        }
        LinkedHashSet<String> unique = new LinkedHashSet<>();
        for (String raw : ids) {
            if (raw == null || raw.isBlank()) {
                throw new BadRequestException("ids contains blank id");
            }
            String id = raw.trim();
            if (id.length() > 64) {
                throw new BadRequestException("rule id too long");
            }
            unique.add(id);
        }
        if (ids.size() > MAX_BATCH_STATUS_IDS || unique.size() > MAX_BATCH_STATUS_IDS) {
            throw new BadRequestException("ids exceeds max " + MAX_BATCH_STATUS_IDS);
        }
        List<AlertRule> out = new ArrayList<>(unique.size());
        for (String id : unique) {
            out.add(updateStatus(userId, id, status));
        }
        return out;
    }

    /**
     * 规则 Dry-Run 试跑：基于 Redis 当前行情快照即时评估条件，不落库、不写 Outbox。
     * 返回 {matched, currentPrice, currentPct, currentVolume, currentAmount, reason}。
     */
    public Map<String, Object> dryRun(String market, String symbol, String ruleType, String conditionJson) {
        if (market == null || market.isBlank() || symbol == null || symbol.isBlank()) {
            throw new BadRequestException("market/symbol required");
        }
        String mkt = market.trim().toUpperCase(Locale.ROOT);
        if (!ALLOWED_MARKETS.contains(mkt)) {
            throw new BadRequestException("unsupported market: " + market);
        }
        if (ruleType == null || ruleType.isBlank()) {
            throw new BadRequestException("ruleType required");
        }
        String rt = ruleType.trim().toUpperCase(Locale.ROOT);
        String canonical;
        try {
            canonical = RuleConditionValidator.canonicalize(rt, conditionJson);
        } catch (IllegalArgumentException e) {
            throw new BadRequestException("invalid condition: " + e.getMessage());
        }
        String sym = symbol.trim();
        if (quoteService == null) {
            throw new BadRequestException("quote snapshot unavailable");
        }
        List<Map<Object, Object>> snaps = quoteService.snapshot(mkt, List.of(sym));
        Map<Object, Object> snap = snaps == null || snaps.isEmpty() ? null : snaps.get(0);

        Map<String, Object> out = new LinkedHashMap<>();
        if (snap == null || snap.isEmpty()) {
            out.put("matched", false);
            out.put("currentPrice", null);
            out.put("currentPct", null);
            out.put("currentVolume", null);
            out.put("currentAmount", null);
            out.put("reason", "no quote snapshot");
            return out;
        }
        Double price = firstNumber(snap, "last", "last_price", "price");
        Double volume = firstNumber(snap, "vol", "volume");
        Double amount = firstNumber(snap, "amount");
        Double preClose = firstNumber(snap, "pre_close", "preClose");
        Double pct = firstNumber(snap, "pct", "pct_chg");
        if (pct == null && price != null && preClose != null && preClose > 0) {
            pct = (price - preClose) / preClose * 100.0;
        }
        out.put("currentPrice", price);
        out.put("currentPct", pct);
        out.put("currentVolume", volume);
        out.put("currentAmount", amount);

        JsonNode cond;
        try {
            cond = om.readTree(canonical);
        } catch (Exception e) {
            throw new BadRequestException("invalid condition");
        }
        EvalResult res = evaluateDryRun(rt, cond, mkt, sym, snap, price, pct, volume, amount, preClose);
        out.put("matched", res.matched());
        out.put("reason", res.reason());
        return out;
    }

    private record EvalResult(boolean matched, String reason) {}

    private static EvalResult eval(boolean matched, String reason) {
        return new EvalResult(matched, reason);
    }

    private EvalResult evaluateDryRun(String ruleType, JsonNode c, String market, String symbol,
                                      Map<Object, Object> snap, Double price, Double pct,
                                      Double volume, Double amount, Double preClose) {
        return switch (ruleType) {
            case "PRICE_ABOVE" -> {
                if (price == null) yield eval(false, "missing snapshot field: last");
                double th = c.path("threshold").asDouble();
                boolean hit = price > th;
                yield eval(hit, (hit ? "last " : "last ") + fmt(price) + (hit ? " > " : " <= ") + "threshold " + fmt(th));
            }
            case "PRICE_BELOW" -> {
                if (price == null) yield eval(false, "missing snapshot field: last");
                double th = c.path("threshold").asDouble();
                boolean hit = price < th;
                yield eval(hit, "last " + fmt(price) + (hit ? " < " : " >= ") + "threshold " + fmt(th));
            }
            case "PRICE_RANGE" -> {
                if (price == null) yield eval(false, "missing snapshot field: last");
                double low = c.path("low").asDouble();
                double high = c.path("high").asDouble();
                boolean hit = price >= low && price <= high;
                yield eval(hit, "last " + fmt(price) + (hit ? " in [" : " outside [") + fmt(low) + ", " + fmt(high) + "]");
            }
            case "PCT_CHANGE" -> evalPctChange(c, market, symbol, price, pct, preClose);
            case "INDICATOR" -> evalIndicator(c, market, symbol, snap, price, pct, volume, amount, preClose);
            default -> eval(false, "unsupported ruleType: " + ruleType);
        };
    }

    private EvalResult evalPctChange(JsonNode c, String market, String symbol,
                                     Double price, Double pct, Double preClose) {
        if (pct == null) {
            return eval(false, "missing snapshot field: pct");
        }
        boolean limit = c.path("limit").asBoolean(false);
        String direction = c.path("direction").asText("both");
        if (limit) {
            if (!"A_SHARE".equals(market)) {
                return eval(false, "limit rule only applies to A_SHARE");
            }
            boolean st = c.path("st").asBoolean(false);
            double board = boardLimitPct(symbol, st);
            double th = c.has("threshold") && c.get("threshold").isNumber()
                    ? c.get("threshold").asDouble() : board - 0.2;
            boolean up = !"down".equals(direction);
            boolean hit = up ? pct >= th : pct <= -th;
            return eval(hit, "pct " + fmt(pct) + (up ? " >= " : " <= ")
                    + (up ? fmt(th) : "-" + fmt(th)) + "% (limit)");
        }
        double th = c.path("threshold").asDouble();
        boolean hit;
        String desc;
        switch (direction) {
            case "up" -> {
                hit = pct >= th;
                desc = "pct " + fmt(pct) + (hit ? " >= " : " < ") + fmt(th) + "%";
            }
            case "down" -> {
                hit = pct <= -th;
                desc = "pct " + fmt(pct) + (hit ? " <= " : " > ") + "-" + fmt(th) + "%";
            }
            default -> {
                hit = Math.abs(pct) >= th;
                desc = "abs(pct) " + fmt(Math.abs(pct)) + (hit ? " >= " : " < ") + fmt(th) + "%";
            }
        }
        return eval(hit, desc);
    }

    private EvalResult evalIndicator(JsonNode c, String market, String symbol,
                                     Map<Object, Object> snap, Double price, Double pct,
                                     Double volume, Double amount, Double preClose) {
        String ind = c.path("indicator").asText("");
        switch (ind) {
            case "VOLUME": {
                if (volume == null) return eval(false, "missing snapshot field: vol");
                double val = c.path("value").asDouble();
                boolean gt = ">".equals(c.path("op").asText(""));
                boolean hit = gt ? volume > val : volume < val;
                return eval(hit, "volume " + fmt(volume) + (gt ? (hit ? " > " : " <= ") : (hit ? " < " : " >= ")) + fmt(val));
            }
            case "AMOUNT": {
                if (amount == null) return eval(false, "missing snapshot field: amount");
                double val = c.path("value").asDouble();
                boolean hit = amount > val;
                return eval(hit, "amount " + fmt(amount) + (hit ? " > " : " <= ") + fmt(val));
            }
            case "PCT_RANGE": {
                if (pct == null) return eval(false, "missing snapshot field: pct");
                double low = c.path("low_pct").asDouble();
                double high = c.path("high_pct").asDouble();
                boolean hit = pct >= low && pct <= high;
                String dir = c.path("direction").asText("both");
                if ("up".equals(dir)) hit = hit && pct >= 0;
                else if ("down".equals(dir)) hit = hit && pct <= 0;
                return eval(hit, "pct " + fmt(pct) + (hit ? " in [" : " outside [") + fmt(low) + ", " + fmt(high) + "]");
            }
            case "AMPLITUDE": {
                Double amplitude = firstNumber(snap, "amplitude", "amplitude_pct");
                if (amplitude == null) {
                    Double high = firstNumber(snap, "high", "high_price");
                    Double low = firstNumber(snap, "low", "low_price");
                    if (high != null && low != null && preClose != null && preClose > 0) {
                        amplitude = (high - low) / preClose * 100.0;
                    }
                }
                if (amplitude == null) return eval(false, "missing snapshot field: amplitude");
                double val = c.path("value").asDouble();
                boolean hit = amplitude > val;
                return eval(hit, "amplitude " + fmt(amplitude) + "% " + (hit ? " > " : " <= ") + fmt(val) + "%");
            }
            case "LIMIT_UP": {
                if (!"A_SHARE".equals(market)) return eval(false, "LIMIT_UP only applies to A_SHARE");
                if (pct == null) return eval(false, "missing snapshot field: pct");
                boolean st = c.path("st").asBoolean(false);
                double th = c.has("threshold") && c.get("threshold").isNumber()
                        ? c.get("threshold").asDouble() : boardLimitPct(symbol, st) - 0.2;
                boolean hit = pct >= th;
                return eval(hit, "pct " + fmt(pct) + (hit ? " >= " : " < ") + "limit_up " + fmt(th) + "%");
            }
            case "COMPOSITE": {
                boolean hit = evalComposite(c, market, symbol, snap, price, pct, volume, amount, preClose, 1);
                return eval(hit, hit ? "composite condition matched" : "composite condition not matched");
            }
            default:
                return eval(false, "unsupported indicator: " + ind);
        }
    }

    private boolean evalComposite(JsonNode node, String market, String symbol,
                                  Map<Object, Object> snap, Double price, Double pct,
                                  Double volume, Double amount, Double preClose, int depth) {
        if (depth > 2 || node == null || !node.isObject()) return false;
        boolean hasAll = node.has("all");
        boolean hasAny = node.has("any");
        if (hasAll == hasAny) return false;
        JsonNode items = node.get(hasAll ? "all" : "any");
        if (items == null || !items.isArray() || items.isEmpty()) return false;
        for (JsonNode child : items) {
            boolean hit;
            if (child.has("all") || child.has("any")) {
                hit = evalComposite(child, market, symbol, snap, price, pct, volume, amount, preClose, depth + 1);
            } else {
                String type = child.path("type").asText("");
                hit = switch (type) {
                    case "PRICE_ABOVE" -> price != null && price > child.path("threshold").asDouble();
                    case "PRICE_BELOW" -> price != null && price < child.path("threshold").asDouble();
                    case "PRICE_RANGE" -> price != null
                            && price >= child.path("low").asDouble()
                            && price <= child.path("high").asDouble();
                    case "PCT_CHANGE" -> evalPctChange(child, market, symbol, price, pct, preClose).matched();
                    case "VOLUME_ABOVE" -> volume != null && volume > child.path("threshold").asDouble();
                    case "VOLUME_BELOW" -> volume != null && volume < child.path("threshold").asDouble();
                    case "AMOUNT_ABOVE" -> amount != null && amount > child.path("threshold").asDouble();
                    case "PCT_RANGE" -> {
                        if (pct == null) yield false;
                        boolean h = pct >= child.path("low_pct").asDouble()
                                && pct <= child.path("high_pct").asDouble();
                        String dir = child.path("direction").asText("both");
                        if ("up".equals(dir)) h = h && pct >= 0;
                        else if ("down".equals(dir)) h = h && pct <= 0;
                        yield h;
                    }
                    default -> false;
                };
            }
            if (hasAll && !hit) return false;
            if (hasAny && hit) return true;
        }
        return hasAll;
    }

    private static double boardLimitPct(String symbol, boolean st) {
        if (st) return 5.0;
        if (symbol == null) return 10.0;
        if (symbol.startsWith("688") || symbol.startsWith("689")
                || symbol.startsWith("300") || symbol.startsWith("301")) return 20.0;
        if (symbol.startsWith("43") || symbol.startsWith("83") || symbol.startsWith("92")) return 30.0;
        return 10.0;
    }

    private static Double firstNumber(Map<?, ?> snap, String... keys) {
        for (String key : keys) {
            if (!snap.containsKey(key)) continue;
            Double v = parseNumber(snap.get(key));
            if (v != null) return v;
        }
        return null;
    }

    private static Double parseNumber(Object raw) {
        if (raw == null) return null;
        if (raw instanceof Number n) return n.doubleValue();
        String s = String.valueOf(raw).trim().replace(",", "");
        if (s.isEmpty()) return null;
        try {
            return Double.parseDouble(s);
        } catch (NumberFormatException e) {
            return null;
        }
    }

    private static String fmt(double v) {
        if (v == Math.rint(v)) return String.format(Locale.ROOT, "%.0f", v);
        return String.format(Locale.ROOT, "%.4f", v).replaceAll("0+$", "").replaceAll("\\.$", "");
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

    /** API 订阅规则落库 + outbox（供 SubscribeService 复用，与 H5 规则写入同一事务语义）。 */
    @Transactional
    public AlertRule persistApiSubscribe(AlertRule r) {
        if (r.getVersion() <= 0) {
            r.setVersion(1L);
        }
        if (r.getStatus() == 0) {
            r.setStatus(1);
        }
        mapper.insertSubscribe(r);
        outbox(r.getId(), "RULE_UPSERT", r);
        return r;
    }

    /** 停用规则（按 subscribeKey/规则 ID 退订复用）：更新状态并写 RULE_DELETE outbox。 */
    @Transactional
    public AlertRule deactivate(AlertRule cur) {
        Long newVersion = mapper.updateStatus(cur.getId(), cur.getUserId(), 0);
        if (newVersion == null) {
            throw new NotFoundException("rule not found");
        }
        cur.setStatus(0);
        cur.setVersion(newVersion);
        outbox(cur.getId(), "RULE_DELETE", cur);
        return cur;
    }

    private void validate(AlertRule in) {
        if (in.getCondition() == null || in.getCondition().isBlank()) {
            throw new BadRequestException("condition required");
        }
        if (in.getMarket() == null || in.getSymbol() == null) {
            throw new BadRequestException("market/symbol required");
        }
        String market = in.getMarket().trim().toUpperCase(Locale.ROOT);
        if (!ALLOWED_MARKETS.contains(market)) {
            throw new BadRequestException("unsupported market: " + in.getMarket());
        }
        in.setMarket(market);
        if (in.getRuleType() != null) {
            in.setRuleType(in.getRuleType().trim().toUpperCase(Locale.ROOT));
        }
        if (in.getChannelPrefer() != null) {
            in.setChannelPrefer(normalizeChannelPrefer(in.getChannelPrefer()));
        }
        // ADR-042：条件 schema 校验 + 规范化（畸形 400 拒绝；canonical 形态入库并经 outbox 下发）
        try {
            in.setCondition(RuleConditionValidator.canonicalize(in.getRuleType(), in.getCondition()));
        } catch (IllegalArgumentException e) {
            throw new BadRequestException("invalid condition: " + e.getMessage());
        }
    }

    /** 渠道偏好白名单校验并规范化（补齐 wecom；非法渠道抛 400）。 */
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

    /** 校验并保存规则级多端点 ID 列表（归属/启用校验 + Jackson 序列化写入 endpointIdsJson）。 */
    public void normalizeEndpoints(String userId, AlertRule rule) {
        normalizeEndpoints(userId, rule, null);
    }

    public void normalizeEndpoints(String userId, AlertRule rule, WebhookEndpointService validator) {
        boolean provided = rule.getEndpointIds() != null || rule.getEndpointIdsJson() != null;
        if (!provided) {
            return;
        }
        List<String> raw;
        if (rule.getEndpointIds() != null) {
            raw = rule.getEndpointIds();
        } else {
            raw = parseEndpointJson(rule.getEndpointIdsJson());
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
        WebhookEndpointService svc = validator != null ? validator : endpointService;
        if (!eps.isEmpty() && svc != null) {
            List<WebhookEndpoint> owned = svc.resolveOwnedEnabled(userId, eps);
            if (owned.size() != eps.size()) {
                throw new BadRequestException("endpointIds contains endpoint not owned or disabled");
            }
        }
        rule.setEndpointIds(eps);
        try {
            rule.setEndpointIdsJson(eps.isEmpty() ? null : om.writeValueAsString(eps));
        } catch (Exception e) {
            throw new BadRequestException("invalid endpointIds");
        }
    }

    private List<String> parseEndpointJson(String json) {
        if (json == null || json.isBlank()) {
            return List.of();
        }
        try {
            JsonNode n = om.readTree(json);
            if (n == null || !n.isArray()) {
                throw new BadRequestException("endpointIdsJson must be a JSON array");
            }
            List<String> out = new ArrayList<>();
            for (JsonNode item : n) {
                if (!item.isTextual()) {
                    throw new BadRequestException("endpointIdsJson must contain strings");
                }
                out.add(item.asText());
            }
            return out;
        } catch (BadRequestException e) {
            throw e;
        } catch (Exception e) {
            throw new BadRequestException("invalid endpointIdsJson");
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
        if (rule.getEndpointIdsJson() != null) {
            payload.put("endpointIdsJson", rule.getEndpointIdsJson());
        }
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
