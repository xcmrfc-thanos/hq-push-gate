package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.springframework.beans.factory.annotation.Qualifier;
import org.springframework.dao.DataAccessException;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Service;
import org.springframework.web.client.RestClient;

import java.time.Duration;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * 历史K线查询（GET /quote/kline，docs/04 §6：缓存→CK/Doris）。
 * 读模型：1m/5m 为基期（Flink 实时聚合 / Baostock 深历史回填，docs/09 §5.1 Branch 4）；
 * 15/30/60/1440 由 1m 查询时滚动聚合。CK HTTP 接口 + {name:Type} 参数占位（全参数绑定）；
 * 查询去重不依赖 FINAL（docs/07 §8）。
 */
@Service
public class KlineService {

    private static final long CACHE_TTL_SECONDS = 60;
    public static final int MAX_LIMIT = 1000;
    public static final Set<Integer> ALLOWED_PERIODS = Set.of(1, 5, 15, 30, 60, 1440);
    private static final long DAY_MS = 24L * 60 * 60 * 1000;
    private static final long MIN_LOOKBACK_MS = 14 * DAY_MS;
    private static final long MAX_LOOKBACK_MS = 90 * DAY_MS;

    private final RestClient ck;
    private final StringRedisTemplate redis;
    private final ObjectMapper mapper;

    public KlineService(@Qualifier("ckRestClient") RestClient ck, StringRedisTemplate redis,
                        ObjectMapper mapper) {
        this.ck = ck;
        this.redis = redis;
        this.mapper = mapper;
    }

    public static boolean isValidPeriod(Integer period) {
        return period != null && ALLOWED_PERIODS.contains(period);
    }

    public static boolean isValidLimit(Integer limit) {
        return limit != null && limit >= 1 && limit <= MAX_LIMIT;
    }

    /** 单根K线：t=begin_ts(ms)，o/h/l/c，v=量（股/份），a=额。 */
    public List<Map<String, Object>> klines(String market, String symbol, int period,
                                            Long start, Long end, int limit) throws Exception {
        if (!isValidPeriod(period)) {
            throw new IllegalArgumentException("invalid period");
        }
        if (!isValidLimit(limit)) {
            throw new IllegalArgumentException("invalid limit");
        }

        // 显式区间直查；最新 N 根（start/end 均为空）才走短 TTL 缓存，避免翻页结果互相污染
        final boolean latestMode = (start == null && end == null);
        final String cacheKey = "kline:hist:%s:%s:%d:%d".formatted(market, symbol, period, limit);
        if (latestMode && redis != null) {
            try {
                String cached = redis.opsForValue().get(cacheKey);
                if (cached != null) {
                    try {
                        return mapper.readValue(cached, mapper.getTypeFactory()
                                .constructCollectionType(List.class, LinkedHashMap.class));
                    } catch (Exception ignored) {
                        // 缓存损坏：忽略并回源 CK
                    }
                }
            } catch (DataAccessException ignored) {
                // Redis 抖动降级直查 ClickHouse，不因缓存故障返回 500
            }
        }

        List<Map<String, Object>> bars = period <= 5
                ? queryBase(market, symbol, period, start, end, limit)
                : queryRollup(market, symbol, period, start, end, limit);

        if (latestMode && !bars.isEmpty() && redis != null) {
            try {
                redis.opsForValue().set(cacheKey, mapper.writeValueAsString(bars),
                        Duration.ofSeconds(CACHE_TTL_SECONDS));
            } catch (DataAccessException ignored) {
                // 缓存写失败不影响查询结果
            }
        }
        return bars;
    }

    /** CK 查询：SQL 文本静态、业务值经 {name:Type} 占位下发，结果为 FORMAT JSON。 */
    private JsonNode ckQuery(String sql, Map<String, Object> params) {
        StringBuilder qs = new StringBuilder("query=").append(encode(sql));
        params.forEach((k, v) -> qs.append("&param_").append(k)
                .append("=").append(encode(String.valueOf(v))));
        String body = ck.get()
                .uri(java.net.URI.create("/?" + qs))
                .retrieve().body(String.class);
        try {
            return mapper.readTree(body == null ? "[]" : body).path("data");
        } catch (Exception e) {
            throw new IllegalStateException("bad ck response", e);
        }
    }

    private String encode(String s) {
        return java.net.URLEncoder.encode(s, java.nio.charset.StandardCharsets.UTF_8);
    }

    /** 根据 period * limit 估算初始回溯窗口：下限 14 天（覆盖节假日），上限 90 天，不足再扩展。 */
    static long initialLookbackMs(int period, int limit) {
        long span = (long) period * limit * 60_000L * 3L;
        if (span < MIN_LOOKBACK_MS) {
            return MIN_LOOKBACK_MS;
        }
        if (span > MAX_LOOKBACK_MS) {
            return MAX_LOOKBACK_MS;
        }
        return span;
    }

    /** 基期直查：ReplacingMergeTree 同 event_id 多版本按 ingest_version 取最新（docs/07 §8）。 */
    private List<Map<String, Object>> queryBase(String market, String symbol, int period,
                                                Long start, Long end, int limit) {
        if (start == null && end == null) {
            long now = System.currentTimeMillis();
            long hi = now + 1;
            long lookback = initialLookbackMs(period, limit);
            List<Map<String, Object>> bars = queryBaseRange(
                    market, symbol, period, now - lookback, hi, limit, true);
            if (bars.size() >= limit) {
                return bars;
            }
            if (lookback < MAX_LOOKBACK_MS) {
                bars = queryBaseRange(market, symbol, period, now - MAX_LOOKBACK_MS, hi, limit, true);
                if (bars.size() >= limit) {
                    return bars;
                }
            }
            return queryBaseRange(market, symbol, period, 0, hi, limit, true);
        }
        boolean desc = start == null;
        return queryBaseRange(market, symbol, period,
                start == null ? 0L : start, end == null ? Long.MAX_VALUE : end, limit, desc);
    }

    private List<Map<String, Object>> queryBaseRange(String market, String symbol, int period,
                                                     long lo, long hi, int limit, boolean desc) {
        String sql = """
                SELECT begin_ts, open, high, low, close, volume, amount FROM (
                  SELECT event_id, ingest_version, begin_ts, open, high, low, close, volume, amount,
                         row_number() OVER (PARTITION BY event_id ORDER BY ingest_version DESC) AS rn
                  FROM kline_local
                  WHERE market = {mkt:String} AND symbol = {sym:String} AND period_min = {per:UInt16}
                    AND begin_ts >= {lo:Int64} AND begin_ts < {hi:Int64}
                ) WHERE rn = 1
                ORDER BY begin_ts %s LIMIT {lim:UInt32} FORMAT JSON
                """.formatted(desc ? "DESC" : "ASC");
        JsonNode rows = ckQuery(sql, Map.of(
                "mkt", market, "sym", symbol, "per", period,
                "lo", lo, "hi", hi,
                "lim", limit));
        List<Map<String, Object>> out = new ArrayList<>();
        for (JsonNode r : rows) {
            out.add(bar(r.path("begin_ts").asLong(), r.path("open").asDouble(),
                    r.path("high").asDouble(), r.path("low").asDouble(),
                    r.path("close").asDouble(), r.path("volume").asDouble(),
                    r.path("amount").asDouble()));
        }
        if (desc) {
            java.util.Collections.reverse(out);
        }
        return out;
    }

    /** 高周期由 1m 滚动聚合（argMin/argMax 定首尾，min/max 定极值），桶长为参数。 */
    private List<Map<String, Object>> queryRollup(String market, String symbol, int period,
                                                  Long start, Long end, int limit) {
        if (start == null && end == null) {
            long now = System.currentTimeMillis();
            long hi = now + 1;
            long lookback = initialLookbackMs(period, limit);
            List<Map<String, Object>> bars = queryRollupRange(
                    market, symbol, period, now - lookback, hi, limit, true);
            if (bars.size() >= limit) {
                return bars;
            }
            if (lookback < MAX_LOOKBACK_MS) {
                bars = queryRollupRange(market, symbol, period, now - MAX_LOOKBACK_MS, hi, limit, true);
                if (bars.size() >= limit) {
                    return bars;
                }
            }
            return queryRollupRange(market, symbol, period, 0, hi, limit, true);
        }
        boolean desc = start == null;
        return queryRollupRange(market, symbol, period,
                start == null ? 0L : start, end == null ? Long.MAX_VALUE : end, limit, desc);
    }

    private List<Map<String, Object>> queryRollupRange(String market, String symbol, int period,
                                                       long lo, long hi, int limit, boolean desc) {
        long bucketMs = period * 60_000L;
        String sql = """
                SELECT bucket_ms,
                       argMin(open, begin_ts)  AS open,
                       max(high)               AS high,
                       min(low)                AS low,
                       argMax(close, begin_ts) AS close,
                       sum(volume)             AS volume,
                       sum(amount)             AS amount
                FROM (
                  SELECT event_id, ingest_version, begin_ts, open, high, low, close, volume, amount,
                         intDiv(begin_ts, {bkt:Int64}) * {bkt:Int64} AS bucket_ms,
                         row_number() OVER (PARTITION BY event_id ORDER BY ingest_version DESC) AS rn
                  FROM kline_local
                  WHERE market = {mkt:String} AND symbol = {sym:String} AND period_min = 1
                    AND begin_ts >= {lo:Int64} AND begin_ts < {hi:Int64}
                ) WHERE rn = 1
                GROUP BY bucket_ms
                ORDER BY bucket_ms %s LIMIT {lim:UInt32} FORMAT JSON
                """.formatted(desc ? "DESC" : "ASC");
        JsonNode rows = ckQuery(sql, Map.of(
                "bkt", bucketMs, "mkt", market, "sym", symbol,
                "lo", lo, "hi", hi,
                "lim", limit));
        List<Map<String, Object>> out = new ArrayList<>();
        for (JsonNode r : rows) {
            out.add(bar(r.path("bucket_ms").asLong(), r.path("open").asDouble(),
                    r.path("high").asDouble(), r.path("low").asDouble(),
                    r.path("close").asDouble(), r.path("volume").asDouble(),
                    r.path("amount").asDouble()));
        }
        if (desc) {
            java.util.Collections.reverse(out);
        }
        return out;
    }

    private Map<String, Object> bar(long t, double o, double h, double l, double c, double v, double a) {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("t", t);
        m.put("o", o);
        m.put("h", h);
        m.put("l", l);
        m.put("c", c);
        m.put("v", v);
        m.put("a", a);
        return m;
    }
}
