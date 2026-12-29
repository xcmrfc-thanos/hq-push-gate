package com.hqpush.biz.application;

import com.hqpush.biz.infrastructure.persistence.SymbolMetaMapper;
import org.springframework.dao.DataAccessException;
import org.springframework.data.redis.core.RedisOperations;
import org.springframework.data.redis.core.SessionCallback;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Service;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * 行情快照查询与标的检索服务（Redis Pipeline 批量读取热快照 + PostgreSQL {@code symbol_meta} 模糊检索）。
 */
@Service
public class QuoteService {

    private final StringRedisTemplate redis;
    private final SymbolMetaMapper symbolMeta;

    public QuoteService(StringRedisTemplate redis, SymbolMetaMapper symbolMeta) {
        this.redis = redis;
        this.symbolMeta = symbolMeta;
    }

    public List<Map<Object, Object>> snapshot(String market, List<String> symbols) {
        if (symbols.isEmpty()) {
            return List.of();
        }
        List<Object> results = redis.executePipelined(new SessionCallback<Object>() {
            @Override
            @SuppressWarnings("unchecked")
            public <K, V> Object execute(RedisOperations<K, V> operations) throws DataAccessException {
                RedisOperations<String, String> ops =
                        (RedisOperations<String, String>) (RedisOperations<?, ?>) operations;
                for (String s : symbols) {
                    ops.opsForHash().entries("snap:" + market + ":" + s);
                }
                return null;
            }
        });
        List<Map<Object, Object>> out = new ArrayList<>(symbols.size());
        if (results != null) {
            int n = Math.min(results.size(), symbols.size());
            for (int i = 0; i < n; i++) {
                Object r = results.get(i);
                if (r instanceof Map<?, ?> m && !m.isEmpty()) {
                    Map<Object, Object> snap = new LinkedHashMap<>();
                    m.forEach(snap::put);
                    snap.put("symbol", symbols.get(i));
                    out.add(snap);
                }
            }
        }
        return out;
    }

    /** 标的模糊检索（转义 LIKE 通配符，单次最多返回 20 条）。 */
    public List<Map<String, Object>> search(String keyword, String market) {
        if (keyword == null || keyword.isBlank()) {
            return List.of();
        }
        String m = (market == null || market.isBlank()) ? null : market.trim();
        String pattern = "%" + escapeLike(keyword.trim()) + "%";
        List<Map<String, Object>> rows = symbolMeta.search(pattern, m);
        if (rows == null || rows.isEmpty()) {
            return List.of();
        }
        List<Map<String, Object>> out = new ArrayList<>(rows.size());
        for (Map<String, Object> row : rows) {
            if (row == null) {
                continue;
            }
            Map<String, Object> item = new LinkedHashMap<>(row);
            Object symbol = item.getOrDefault("symbol", item.get("code"));
            if (symbol != null) {
                item.putIfAbsent("symbol", symbol);
                item.putIfAbsent("code", symbol);
            }
            out.add(item);
        }
        return out;
    }

    /** 转义 LIKE 通配符（配合 SQL {@code ESCAPE '\'} 防止通配符注入）。 */
    public static String escapeLike(String raw) {
        return raw.replace("\\", "\\\\")
                .replace("%", "\\%")
                .replace("_", "\\_");
    }
}
