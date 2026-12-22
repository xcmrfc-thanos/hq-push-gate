package com.hqpush.biz.application.radar;

import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.domain.StrategyRadarMapper;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.dao.DataAccessException;
import org.springframework.data.redis.core.RedisOperations;
import org.springframework.data.redis.core.SessionCallback;
import org.springframework.data.redis.core.StringRedisTemplate;

import java.time.Duration;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * 雷达标的冷却存储：Redis multiGet/Pipeline 批量查写（1 次 RTT 消除逐标的 N+1），
 * Redis 不可用时降级为单条批量 PG 查询；只在派发成功后写入冷却，radar_enter/radar_exit 分别冷却。
 */
public class RadarCooldownStore {

    private static final Logger log = LoggerFactory.getLogger(RadarCooldownStore.class);
    private static final String PREFIX = "radar:cd:";
    private static final String ENTER = "radar_enter";
    private static final String EXIT = "radar_exit";

    private final StrategyRadarMapper mapper;
    private final StringRedisTemplate redis;

    public RadarCooldownStore(StrategyRadarMapper mapper, StringRedisTemplate redis) {
        this.mapper = mapper;
        this.redis = redis;
    }

    /** 过滤仍在冷却期内的标的（保留空 symbol 行，与原语义一致）。 */
    public List<Map<String, Object>> filter(StrategyRadar radar, List<Map<String, Object>> rows, String eventType) {
        if (radar == null || radar.getCooldownSec() <= 0 || rows == null || rows.isEmpty()) {
            return rows == null ? List.of() : rows;
        }
        List<String> symbols = distinctSymbols(rows);
        if (symbols.isEmpty()) {
            return rows;
        }
        Set<String> cooling = coolingSymbols(radar, symbols, eventType);
        if (cooling.isEmpty()) {
            return rows;
        }
        List<Map<String, Object>> out = new ArrayList<>(rows.size());
        for (Map<String, Object> row : rows) {
            String sym = String.valueOf(row.getOrDefault("symbol", ""));
            if (sym.isBlank() || !cooling.contains(sym)) {
                out.add(row);
            }
        }
        return out;
    }

    public Set<String> coolingSymbols(StrategyRadar radar, List<String> symbols, String eventType) {
        if (radar == null || radar.getCooldownSec() <= 0 || symbols == null || symbols.isEmpty()) {
            return Set.of();
        }
        if (redis != null) {
            try {
                List<String> keys = new ArrayList<>(symbols.size());
                for (String symbol : symbols) {
                    keys.add(key(radar.getId(), eventType, symbol));
                }
                List<String> values = redis.opsForValue().multiGet(keys);
                Set<String> cooling = new LinkedHashSet<>();
                if (values != null) {
                    int n = Math.min(values.size(), symbols.size());
                    for (int i = 0; i < n; i++) {
                        if (values.get(i) != null) {
                            cooling.add(symbols.get(i));
                        }
                    }
                }
                return cooling;
            } catch (Exception e) {
                log.debug("redis cooldown batch check failed, fallback PG radar={}: {}", radar.getId(), e.getMessage());
            }
        }
        try {
            // 单条批量查询：按 symbols 数组一次性查回仍在冷却期的标的，替代逐 symbol 查询。
            List<String> hit = mapper.recentCoolingSymbols(
                    radar.getId(), eventType, toPgArray(symbols), radar.getCooldownSec());
            return hit == null ? Set.of() : new LinkedHashSet<>(hit);
        } catch (Exception e) {
            log.debug("PG batch cooldown check failed radar={}: {}", radar.getId(), e.getMessage());
            return Set.of();
        }
    }

    /** 仅在派发成功后写入冷却；Redis Pipeline 1 次 RTT 批量写 TTL。 */
    public void mark(StrategyRadar radar, List<Map<String, Object>> rows, String eventType) {
        if (radar == null || radar.getCooldownSec() <= 0 || rows == null || rows.isEmpty()) {
            return;
        }
        List<String> symbols = distinctSymbols(rows);
        if (symbols.isEmpty() || redis == null) {
            return;
        }
        Duration ttl = Duration.ofSeconds(radar.getCooldownSec());
        try {
            redis.executePipelined(new SessionCallback<Object>() {
                @Override
                @SuppressWarnings("unchecked")
                public <K, V> Object execute(RedisOperations<K, V> operations) throws DataAccessException {
                    RedisOperations<String, String> ops =
                            (RedisOperations<String, String>) (RedisOperations<?, ?>) operations;
                    for (String symbol : symbols) {
                        ops.opsForValue().set(key(radar.getId(), eventType, symbol), "1", ttl);
                    }
                    return null;
                }
            });
        } catch (Exception e) {
            log.debug("redis cooldown pipeline mark failed radar={}: {}", radar.getId(), e.getMessage());
        }
    }

    static String key(String radarId, String eventType, String symbol) {
        String base = PREFIX + radarId + ":";
        if (eventType == null || eventType.isBlank() || ENTER.equals(eventType)) {
            return base + symbol;
        }
        return base + eventType + ":" + symbol;
    }

    private static List<String> distinctSymbols(List<Map<String, Object>> rows) {
        Set<String> symbols = new LinkedHashSet<>();
        for (Map<String, Object> row : rows) {
            String sym = String.valueOf(row.getOrDefault("symbol", ""));
            if (!sym.isBlank()) {
                symbols.add(sym);
            }
        }
        return new ArrayList<>(symbols);
    }

    /** 构造 PostgreSQL text[] 字面量（对引号/反斜杠转义）。 */
    static String toPgArray(List<String> values) {
        StringBuilder sb = new StringBuilder("{");
        for (int i = 0; i < values.size(); i++) {
            if (i > 0) {
                sb.append(',');
            }
            String v = values.get(i).replace("\\", "\\\\").replace("\"", "\\\"");
            sb.append('"').append(v).append('"');
        }
        return sb.append('}').toString();
    }

    public static String enterEvent() {
        return ENTER;
    }

    public static String exitEvent() {
        return EXIT;
    }
}
