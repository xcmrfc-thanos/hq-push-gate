package com.hqpush.biz.application;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.infrastructure.persistence.PgArrays;
import com.hqpush.biz.infrastructure.persistence.SymbolScoreMapper;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Service;

import java.time.Duration;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;

/** 标的 4 维度客观评分查询服务（短 TTL Redis 缓存 + PG {@code symbol_score_latest} 回源）。 */
@Service
public class SymbolScoreService {

    public static final String DISCLAIMER =
            "以上统计与评分仅基于公开历史与行情数据客观计算，供自行参考，不构成任何投资建议。";
    public static final int MAX_BATCH_SYMBOLS = 200;
    private static final Duration CACHE_TTL = Duration.ofSeconds(120);
    private static final TypeReference<LinkedHashMap<String, Object>> MAP_TYPE = new TypeReference<>() {};

    private final SymbolScoreMapper mapper;
    private final StringRedisTemplate redis;
    private final ObjectMapper om;

    public SymbolScoreService(SymbolScoreMapper mapper, StringRedisTemplate redis, ObjectMapper om) {
        this.mapper = mapper;
        this.redis = redis;
        this.om = om;
    }

    public Map<String, Object> getLatest(String market, String symbol) {
        String mkt = normalizeMarket(market);
        String sym = normalizeSymbol(symbol);
        String key = cacheKey(mkt, sym);
        Map<String, Object> cached = readCache(key);
        if (cached != null) return cached;
        SymbolScoreMapper.ScoreRow row = mapper.findOne(mkt, sym);
        if (row == null) throw new NotFoundException("symbol score not found");
        Map<String, Object> view = toView(row);
        writeCache(key, view);
        return view;
    }

    public List<Map<String, Object>> getBatch(String market, List<String> symbols) {
        String mkt = normalizeMarket(market);
        if (symbols == null || symbols.isEmpty()) throw new BadRequestException("symbols required");
        if (symbols.size() > MAX_BATCH_SYMBOLS) throw new BadRequestException("symbols exceeds max " + MAX_BATCH_SYMBOLS);
        LinkedHashSet<String> unique = new LinkedHashSet<>();
        for (String raw : symbols) unique.add(normalizeSymbol(raw));
        List<String> ordered = new ArrayList<>(unique);
        Map<String, Map<String, Object>> resolved = new HashMap<>(ordered.size() * 2);
        List<String> missing = new ArrayList<>();
        if (redis != null) {
            try {
                List<String> vals = redis.opsForValue().multiGet(ordered.stream().map(s -> cacheKey(mkt, s)).toList());
                for (int i = 0; i < ordered.size(); i++) {
                    Map<String, Object> hit = parseCached(vals != null && i < vals.size() ? vals.get(i) : null);
                    if (hit != null) resolved.put(ordered.get(i), hit);
                    else missing.add(ordered.get(i));
                }
            } catch (Exception ignored) {
                missing.clear();
                missing.addAll(ordered);
            }
        } else {
            missing.addAll(ordered);
        }
        if (!missing.isEmpty()) {
            List<SymbolScoreMapper.ScoreRow> rows = mapper.findBatch(mkt, PgArrays.toTextArray(missing));
            if (rows != null) {
                for (SymbolScoreMapper.ScoreRow row : rows) {
                    Map<String, Object> view = toView(row);
                    resolved.put(row.symbol(), view);
                    writeCache(cacheKey(mkt, row.symbol()), view);
                }
            }
        }
        List<Map<String, Object>> out = new ArrayList<>(resolved.size());
        for (String sym : ordered) {
            Map<String, Object> item = resolved.get(sym);
            if (item != null) out.add(item);
        }
        return out;
    }

    private Map<String, Object> toView(SymbolScoreMapper.ScoreRow row) {
        Map<String, Object> m = new LinkedHashMap<>();
        String dateStr = row.scoreDate() == null ? "" : row.scoreDate().toString();
        JsonNode weights = parseJsonObject(row.weightsJson());
        JsonNode factors = parseJsonObject(row.factorsJson());
        m.put("market", row.market());
        m.put("symbol", row.symbol());
        m.put("score_date", dateStr);
        m.put("trade_date", dateStr);
        m.put("total_score", row.totalScore());
        m.put("fundamental_score", row.fundamentalScore());
        m.put("capital_score", row.capitalScore());
        m.put("news_score", row.newsScore());
        m.put("behavior_score", row.behaviorScore());
        m.put("weights_json", weights);
        m.put("factors_json", factors);
        m.put("factors", factors);
        if (row.updatedAt() != null) m.put("updated_at", row.updatedAt().toString());
        m.put("disclaimer", DISCLAIMER);
        return m;
    }

    private JsonNode parseJsonObject(String raw) {
        if (raw == null || raw.isBlank()) return om.createObjectNode();
        try { return om.readTree(raw); } catch (Exception e) { return om.createObjectNode(); }
    }

    private Map<String, Object> readCache(String key) {
        if (redis == null) return null;
        try { return parseCached(redis.opsForValue().get(key)); } catch (Exception ignored) { return null; }
    }

    private Map<String, Object> parseCached(String raw) {
        if (raw == null || raw.isBlank()) return null;
        try { return om.readValue(raw, MAP_TYPE); } catch (Exception ignored) { return null; }
    }

    private void writeCache(String key, Map<String, Object> value) {
        if (redis == null) return;
        try { redis.opsForValue().set(key, om.writeValueAsString(value), CACHE_TTL); } catch (Exception ignored) {}
    }

    private static String cacheKey(String market, String symbol) { return "score:latest:" + market + ":" + symbol; }

    private static String normalizeMarket(String market) {
        if (market == null || market.isBlank()) throw new BadRequestException("market required");
        String mkt = market.trim().toUpperCase(Locale.ROOT);
        if (!RuleValidator.ALLOWED_MARKETS.contains(mkt)) throw new BadRequestException("unsupported market: " + market);
        return mkt;
    }

    private static String normalizeSymbol(String symbol) {
        if (symbol == null || symbol.isBlank()) throw new BadRequestException("symbol required");
        String sym = symbol.trim();
        if (sym.length() > 32) throw new BadRequestException("symbol too long");
        return sym;
    }
}
