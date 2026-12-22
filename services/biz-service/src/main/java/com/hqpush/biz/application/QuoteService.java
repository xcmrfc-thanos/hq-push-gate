package com.hqpush.biz.application;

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

    public QuoteService(StringRedisTemplate redis) {
        this.redis = redis;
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
            for (Object r : results) {
                if (r instanceof Map<?, ?> m && !m.isEmpty()) {
                    Map<Object, Object> snap = new LinkedHashMap<>();
                    m.forEach(snap::put);
                    out.add(snap);
                }
            }
        }
        return out;
    }
}
