package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.application.exception.QuotaExceededException;
import com.hqpush.biz.application.radar.RadarJson;
import com.hqpush.biz.domain.RadarTriggerLog;
import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.WebhookEndpoint;
import com.hqpush.biz.infrastructure.persistence.StrategyRadarMapper;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.util.List;
import java.util.Locale;
import java.util.Objects;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * 策略雷达配置管理服务（CRUD、配额门禁、端点归属校验与触发日志查询）。
 *
 * <p>扫描执行与重放位于 {@code RadarExecutionService}，定时轮询位于 {@code RadarScheduler}。</p>
 */
@Service
public class StrategyRadarService {

    private static final int MAX_RADARS_PER_USER = 20;
    private static final Set<String> ALLOWED_CHANNELS = Set.of("webhook", "feishu", "dd", "wecom", "email");
    private static final Set<String> ALLOWED_MARKETS = Set.of("A_SHARE", "HK", "US", "CRYPTO");
    private static final Pattern UUID_PATTERN = Pattern.compile(
            "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$");

    private final StrategyRadarMapper mapper;
    private final WebhookEndpointService endpointService;
    private final RadarJson radarJson;

    public StrategyRadarService(StrategyRadarMapper mapper,
                                WebhookEndpointService endpointService,
                                RadarJson radarJson) {
        this.mapper = mapper;
        this.endpointService = endpointService;
        this.radarJson = radarJson;
    }

    public List<StrategyRadar> list(String userId) {
        return mapper.listByUser(userId);
    }

    public StrategyRadar getOwned(String userId, String id) {
        StrategyRadar r = mapper.findById(id);
        if (r == null || !Objects.equals(r.getUserId(), userId)) {
            throw new NotFoundException("radar not found");
        }
        return r;
    }

    @Transactional
    public StrategyRadar create(String userId, String name, String market, String conditionJson,
                                String filtersJson, String sortBy, Integer intervalSec,
                                String channelPrefer, List<String> endpointIds,
                                boolean tradingHoursOnly, Integer cooldownSec) {
        if (name == null || name.isBlank() || name.trim().length() > 64) {
            throw new BadRequestException("radar name required (1..64 chars)");
        }
        String mkt = (market == null || market.isBlank()) ? "A_SHARE" : market.trim().toUpperCase(Locale.ROOT);
        if (!ALLOWED_MARKETS.contains(mkt)) {
            throw new BadRequestException("unsupported market: " + mkt);
        }
        validateJsonObject(conditionJson, "condition");
        if (filtersJson != null && !filtersJson.isBlank()) {
            validateJsonObject(filtersJson, "filters");
        }
        String ch = (channelPrefer == null || channelPrefer.isBlank())
                ? "webhook" : channelPrefer.trim().toLowerCase(Locale.ROOT);
        if (!ALLOWED_CHANNELS.contains(ch)) {
            throw new BadRequestException("unsupported channel: " + ch);
        }
        int interval = intervalSec == null ? 60 : Math.min(Math.max(intervalSec, 30), 3600);
        int cooldown = cooldownSec == null ? 300 : Math.min(Math.max(cooldownSec, 30), 86400);
        List<String> eps = normalizeEndpointIds(endpointIds);
        validateOwnedEndpoints(userId, eps);

        mapper.lockUser(userId);
        if (mapper.countByUser(userId) >= MAX_RADARS_PER_USER) {
            throw new QuotaExceededException("maximum strategy radars reached (" + MAX_RADARS_PER_USER + ")");
        }

        StrategyRadar r = new StrategyRadar();
        r.setUserId(userId);
        r.setName(name.trim());
        r.setMarket(mkt);
        r.setConditionJson(conditionJson);
        r.setFiltersJson((filtersJson == null || filtersJson.isBlank()) ? null : filtersJson);
        r.setSortBy((sortBy == null || sortBy.isBlank()) ? "pct_desc" : sortBy.trim());
        r.setIntervalSec(interval);
        r.setChannelPrefer(ch);
        r.setEndpointIdsJson(eps.isEmpty() ? null : radarJson.toJson(eps));
        r.setTradingHoursOnly(tradingHoursOnly);
        r.setCooldownSec(cooldown);
        r.setStatus(1);
        mapper.insert(r);
        return r;
    }

    @Transactional
    public StrategyRadar update(String userId, String id, String name, String market, String conditionJson,
                                String filtersJson, String sortBy, Integer intervalSec,
                                String channelPrefer, List<String> endpointIds,
                                Boolean tradingHoursOnly, Integer cooldownSec) {
        StrategyRadar r = getOwned(userId, id);
        String nextName = name == null ? r.getName() : name;
        if (nextName == null || nextName.isBlank() || nextName.trim().length() > 64) {
            throw new BadRequestException("radar name required (1..64 chars)");
        }
        String mkt = (market == null || market.isBlank())
                ? r.getMarket() : market.trim().toUpperCase(Locale.ROOT);
        if (!ALLOWED_MARKETS.contains(mkt)) {
            throw new BadRequestException("unsupported market: " + mkt);
        }
        String cond = conditionJson == null ? r.getConditionJson() : conditionJson;
        validateJsonObject(cond, "condition");
        String filters = filtersJson == null ? r.getFiltersJson()
                : (filtersJson.isBlank() ? null : filtersJson);
        if (filters != null && !filters.isBlank()) {
            validateJsonObject(filters, "filters");
        }
        String ch = (channelPrefer == null || channelPrefer.isBlank())
                ? r.getChannelPrefer() : channelPrefer.trim().toLowerCase(Locale.ROOT);
        if (!ALLOWED_CHANNELS.contains(ch)) {
            throw new BadRequestException("unsupported channel: " + ch);
        }
        int interval = intervalSec == null ? r.getIntervalSec()
                : Math.min(Math.max(intervalSec, 30), 3600);
        int cooldown = cooldownSec == null ? r.getCooldownSec()
                : Math.min(Math.max(cooldownSec, 30), 86400);
        List<String> eps = endpointIds == null
                ? radarJson.parseStringList(r.getEndpointIdsJson())
                : normalizeEndpointIds(endpointIds);
        validateOwnedEndpoints(userId, eps);

        r.setName(nextName.trim());
        r.setMarket(mkt);
        r.setConditionJson(cond);
        r.setFiltersJson(filters);
        r.setSortBy((sortBy == null || sortBy.isBlank()) ? r.getSortBy() : sortBy.trim());
        r.setIntervalSec(interval);
        r.setChannelPrefer(ch);
        r.setEndpointIdsJson(eps.isEmpty() ? null : radarJson.toJson(eps));
        if (tradingHoursOnly != null) {
            r.setTradingHoursOnly(tradingHoursOnly);
        }
        r.setCooldownSec(cooldown);
        mapper.update(r);
        return r;
    }

    public StrategyRadar updateStatus(String userId, String id, int status) {
        StrategyRadar r = getOwned(userId, id);
        int next = status == 1 ? 1 : 0;
        mapper.updateStatus(id, userId, next);
        r.setStatus(next);
        return r;
    }

    public void delete(String userId, String id) {
        getOwned(userId, id);
        mapper.delete(id, userId);
    }

    public List<RadarTriggerLog> listLogs(String userId, String radarId, Integer limit, Integer offset) {
        getOwned(userId, radarId);
        int safeLimit = limit == null ? 50 : Math.min(Math.max(limit, 1), 200);
        int safeOffset = offset == null ? 0 : Math.max(offset, 0);
        return mapper.listLogs(radarId, safeLimit, safeOffset);
    }

    private void validateOwnedEndpoints(String userId, List<String> eps) {
        if (!eps.isEmpty() && endpointService != null) {
            List<WebhookEndpoint> owned = endpointService.resolveOwnedEnabled(userId, eps);
            if (owned == null || owned.size() != eps.size()) {
                throw new BadRequestException("endpointIds contains endpoint not owned or disabled");
            }
        }
    }

    private static List<String> normalizeEndpointIds(List<String> endpointIds) {
        if (endpointIds == null) {
            return List.of();
        }
        List<String> eps = endpointIds.stream()
                .filter(id -> id != null && !id.isBlank())
                .map(String::trim)
                .distinct()
                .toList();
        for (String id : eps) {
            if (!UUID_PATTERN.matcher(id).matches()) {
                throw new BadRequestException("endpointIds must be valid UUIDs");
            }
        }
        return eps;
    }

    private void validateJsonObject(String raw, String field) {
        if (raw == null || raw.isBlank()) {
            throw new BadRequestException(field + " required");
        }
        try {
            JsonNode n = radarJson.readTree(raw);
            if (n == null || !n.isObject()) {
                throw new BadRequestException(field + " must be a JSON object");
            }
        } catch (BadRequestException e) {
            throw e;
        } catch (Exception e) {
            throw new BadRequestException(field + " is not valid JSON");
        }
    }
}
