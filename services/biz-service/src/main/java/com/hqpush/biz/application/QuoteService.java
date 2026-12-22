package com.hqpush.biz.application;

import com.hqpush.biz.domain.SymbolMetaMapper;
import org.springframework.dao.DataAccessException;
import org.springframework.data.redis.core.RedisOperations;
import org.springframework.data.redis.core.SessionCallback;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Service;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** 行情快照查询（GET /quote/snapshot）：Redis 热快照，quote-push 写入（docs/04 §5）。 */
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
        // 1 次管道 RTT 批量取回所有快照，替代逐 symbol 串行 entries()（最多 50 次 RTT）
        List<Object> results = redis.executePipelined(new SessionCallback<Object>() {
            @Override
            @SuppressWarnings("unchecked")
            public <K, V> Object execute(RedisOperations<K, V> operations) throws DataAccessException {
                RedisOperations<String, String> ops = (RedisOperations<String, String>) (RedisOperations<?, ?>) operations;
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
                    // 管道返回按请求 symbols 顺序对齐：即使中间标的缺失，也能按索引回填真实 symbol
                    snap.put("symbol", symbols.get(i));
                    out.add(snap);
                }
            }
        }
        return out;
    }

    /** 标的搜索（GET /quote/search）：symbol_meta 按 code/name 模糊匹配，转义通配符并限制 20 条。 */
    public List<Map<String, Object>> search(String keyword, String market) {
        if (keyword == null) {
            return List.of();
        }
        String k = keyword.trim();
        if (k.isEmpty()) {
            return List.of();
        }
        String m = market == null ? null : market.trim();
        if (m != null && m.isEmpty()) {
            m = null;
        }
        String pattern = "%" + escapeLike(k) + "%";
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
            Object symbol = item.get("symbol");
            if (symbol == null) {
                symbol = item.get("code");
            }
            if (symbol != null) {
                item.putIfAbsent("symbol", symbol);
                item.putIfAbsent("code", symbol);
            }
            out.add(item);
        }
        return out;
    }

    /** 转义 LIKE 通配符：先转义反斜杠，再转义 % 与 _（配合 SQL ESCAPE '\'）。 */
    static String escapeLike(String raw) {
        return raw.replace("\\", "\\\\")
                .replace("%", "\\%")
                .replace("_", "\\_");
    }
}
