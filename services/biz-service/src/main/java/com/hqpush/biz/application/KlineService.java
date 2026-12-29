package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.infrastructure.client.ClickHouseQueries;
import org.springframework.beans.factory.annotation.Qualifier;
import org.springframework.dao.DataAccessException;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Service;
import org.springframework.web.client.RestClient;

import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * 历史 K 线查询服务（Redis 短 TTL 缓存 + ClickHouse HTTP 参数化查询）。
 *
 * <p>日线（{@code period == 1440}）直查 {@code stock_daily}；分钟级查询统一采用
 * {@code GROUP BY begin_ts + argMax(..., ingest_version)} 去重，避免窗口函数全量排序。</p>
 */
@Service
public class KlineService {

    private static final long CACHE_TTL_SECONDS = 60;
    public static final int MAX_LIMIT = 1000;
    public static final int DAILY_PERIOD = 1440;
    public static final Set<Integer> ALLOWED_PERIODS = Set.of(1, 5, 15, 30, 60, DAILY_PERIOD);
    private static final long DAY_MS = 24L * 60 * 60 * 1000;
    private static final long MIN_LOOKBACK_MS = 14 * DAY_MS;
    private static final long MAX_LOOKBACK_MS = 90 * DAY_MS;

    private final RestClient ck;
    private final StringRedisTemplate redis;
    private final ObjectMapper mapper;

    public KlineService(@Qualifier("ckRestClient") RestClient ck,
                        StringRedisTemplate redis,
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

    public List<Map<String, Object>> klines(String market, String symbol, int period,
                                            Long start, Long end, int limit) throws Exception {
        if (!isValidPeriod(period)) {
            throw new IllegalArgumentException("invalid period");
        }
        if (!isValidLimit(limit)) {
            throw new IllegalArgumentException("invalid limit");
        }
        boolean latestMode = (start == null && end == null);
        String cacheKey = "kline:hist:%s:%s:%d:%d".formatted(market, symbol, period, limit);
        if (latestMode && redis != null) {
            List<Map<String, Object>> cached = readCache(cacheKey);
            if (cached != null) {
                return cached;
            }
        }
        List<Map<String, Object>> bars;
        if (period == DAILY_PERIOD) {
            bars = queryDaily(market, symbol, start, end, limit);
        } else if (period <= 5) {
            bars = queryBase(market, symbol, period, start, end, limit);
        } else {
            bars = queryRollup(market, symbol, period, start, end, limit);
        }
        if (latestMode && !bars.isEmpty() && redis != null) {
            writeCache(cacheKey, bars);
        }
        return bars;
    }

    private List<Map<String, Object>> readCache(String cacheKey) {
        try {
            String cached = redis.opsForValue().get(cacheKey);
            if (cached != null) {
                return mapper.readValue(cached, mapper.getTypeFactory()
                        .constructCollectionType(List.class, LinkedHashMap.class));
            }
        } catch (Exception ignored) {
            // 缓存异常或损坏时降级回源 ClickHouse
        }
        return null;
    }

    private void writeCache(String cacheKey, List<Map<String, Object>> bars) {
        try {
            redis.opsForValue().set(cacheKey, mapper.writeValueAsString(bars),
                    Duration.ofSeconds(CACHE_TTL_SECONDS));
        } catch (DataAccessException | com.fasterxml.jackson.core.JsonProcessingException ignored) {
            // 缓存写失败不影响主查询
        }
    }

    private JsonNode ckQuery(String sql, Map<String, Object> params) {
        return ClickHouseQueries.queryData(ck, mapper, sql, params);
    }

    static long initialLookbackMs(int period, int limit) {
        long span = (long) period * limit * 60_000L * 3L;
        return Math.min(Math.max(span, MIN_LOOKBACK_MS), MAX_LOOKBACK_MS);
    }

    private List<Map<String, Object>> queryDaily(String market, String symbol,
                                                 Long start, Long end, int limit) {
        boolean desc = (start == null);
        Map<String, Object> params = new LinkedHashMap<>();
        params.put("mkt", market);
        params.put("sym", symbol);
        params.put("lim", limit);
        StringBuilder where = new StringBuilder("WHERE market = {mkt:String} AND symbol = {sym:String}");
        if (start != null) {
            where.append(" AND date >= {loDate:Date}");
            params.put("loDate", epochMsToUtcDate(start));
        }
        if (end != null) {
            where.append(" AND date <= {hiDate:Date}");
            params.put("hiDate", epochMsToUtcDate(end));
        }
        String sql = """
                SELECT toInt64(toUnixTimestamp(toDateTime(date, 'UTC'))) * 1000 AS begin_ts,
                       argMax(open, ingest_version)   AS open,
                       argMax(high, ingest_version)   AS high,
                       argMax(low, ingest_version)    AS low,
                       argMax(close, ingest_version)  AS close,
                       argMax(volume, ingest_version) AS volume,
                       argMax(amount, ingest_version) AS amount
                FROM stock_daily
                %s
                GROUP BY date
                ORDER BY date %s LIMIT {lim:UInt32} FORMAT JSON
                """.formatted(where, desc ? "DESC" : "ASC");
        JsonNode rows = ckQuery(sql, params);
        return toBars(rows, "begin_ts", desc);
    }

    private static String epochMsToUtcDate(long epochMs) {
        return Instant.ofEpochMilli(epochMs).atZone(ZoneOffset.UTC).toLocalDate().toString();
    }

    private List<Map<String, Object>> queryBase(String market, String symbol, int period,
                                                Long start, Long end, int limit) {
        if (start == null && end == null) {
            long now = System.currentTimeMillis();
            long hi = now + 1;
            long lookback = initialLookbackMs(period, limit);
            List<Map<String, Object>> bars = queryBaseRange(market, symbol, period, now - lookback, hi, limit, true);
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
        return queryBaseRange(market, symbol, period,
                start == null ? 0L : start, end == null ? Long.MAX_VALUE : end, limit, start == null);
    }

    private List<Map<String, Object>> queryBaseRange(String market, String symbol, int period,
                                                     long lo, long hi, int limit, boolean desc) {
        String sql = """
                SELECT begin_ts,
                       argMax(open, ingest_version)   AS open,
                       argMax(high, ingest_version)   AS high,
                       argMax(low, ingest_version)    AS low,
                       argMax(close, ingest_version)  AS close,
                       argMax(volume, ingest_version) AS volume,
                       argMax(amount, ingest_version) AS amount
                FROM kline_local
                WHERE market = {mkt:String} AND symbol = {sym:String} AND period_min = {per:UInt16}
                  AND begin_ts >= {lo:Int64} AND begin_ts < {hi:Int64}
                GROUP BY begin_ts
                ORDER BY begin_ts %s LIMIT {lim:UInt32} FORMAT JSON
                """.formatted(desc ? "DESC" : "ASC");
        JsonNode rows = ckQuery(sql, Map.of(
                "mkt", market, "sym", symbol, "per", period, "lo", lo, "hi", hi, "lim", limit));
        return toBars(rows, "begin_ts", desc);
    }

    private List<Map<String, Object>> queryRollup(String market, String symbol, int period,
                                                  Long start, Long end, int limit) {
        if (start == null && end == null) {
            long now = System.currentTimeMillis();
            long hi = now + 1;
            long lookback = initialLookbackMs(period, limit);
            List<Map<String, Object>> bars = queryRollupRange(market, symbol, period, now - lookback, hi, limit, true);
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
        return queryRollupRange(market, symbol, period,
                start == null ? 0L : start, end == null ? Long.MAX_VALUE : end, limit, start == null);
    }

    private List<Map<String, Object>> queryRollupRange(String market, String symbol, int period,
                                                       long lo, long hi, int limit, boolean desc) {
        long bucketMs = period * 60_000L;
        String sql = """
                SELECT intDiv(begin_ts, {bkt:Int64}) * {bkt:Int64} AS bucket_ms,
                       argMin(open, begin_ts)  AS open,
                       max(high)               AS high,
                       min(low)                AS low,
                       argMax(close, begin_ts) AS close,
                       sum(volume)             AS volume,
                       sum(amount)             AS amount
                FROM (
                  SELECT begin_ts,
                         argMax(open, ingest_version)   AS open,
                         argMax(high, ingest_version)   AS high,
                         argMax(low, ingest_version)    AS low,
                         argMax(close, ingest_version)  AS close,
                         argMax(volume, ingest_version) AS volume,
                         argMax(amount, ingest_version) AS amount
                  FROM kline_local
                  WHERE market = {mkt:String} AND symbol = {sym:String} AND period_min = 1
                    AND begin_ts >= {lo:Int64} AND begin_ts < {hi:Int64}
                  GROUP BY begin_ts
                )
                GROUP BY bucket_ms
                ORDER BY bucket_ms %s LIMIT {lim:UInt32} FORMAT JSON
                """.formatted(desc ? "DESC" : "ASC");
        JsonNode rows = ckQuery(sql, Map.of(
                "bkt", bucketMs, "mkt", market, "sym", symbol, "lo", lo, "hi", hi, "lim", limit));
        return toBars(rows, "bucket_ms", desc);
    }

    private static List<Map<String, Object>> toBars(JsonNode rows, String tsField, boolean desc) {
        List<Map<String, Object>> out = new ArrayList<>();
        for (JsonNode r : rows) {
            Map<String, Object> m = new LinkedHashMap<>();
            m.put("t", r.path(tsField).asLong());
            m.put("o", r.path("open").asDouble());
            m.put("h", r.path("high").asDouble());
            m.put("l", r.path("low").asDouble());
            m.put("c", r.path("close").asDouble());
            m.put("v", r.path("volume").asDouble());
            m.put("a", r.path("amount").asDouble());
            out.add(m);
        }
        if (desc) {
            Collections.reverse(out);
        }
        return out;
    }
}
