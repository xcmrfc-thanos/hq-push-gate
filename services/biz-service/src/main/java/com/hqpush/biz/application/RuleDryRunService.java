package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.rulecore.parser.ConditionParser;
import com.hqpush.rulecore.parser.ParsedCondition;
import com.hqpush.rulecore.spec.EvalResult;
import com.hqpush.rulecore.spec.QuoteSnapshot;
import org.springframework.stereotype.Service;

import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;

/**
 * 规则即时试算服务（Dry-Run）：基于当前 Redis 行情快照与 {@code hq-rule-core} AST 规约求值，不落库不写 Outbox。
 */
@Service
public class RuleDryRunService {

    private final QuoteService quoteService;

    public RuleDryRunService(QuoteService quoteService) {
        this.quoteService = quoteService;
    }

    /**
     * 对单条规则条件执行即时求值，返回 {@code {matched, currentPrice, currentPct, currentVolume, currentAmount, reason}}。
     */
    public Map<String, Object> dryRun(String market, String symbol, String ruleType, String conditionJson) {
        if (market == null || market.isBlank() || symbol == null || symbol.isBlank()) {
            throw new BadRequestException("market/symbol required");
        }
        String mkt = market.trim().toUpperCase(Locale.ROOT);
        if (!RuleValidator.ALLOWED_MARKETS.contains(mkt)) {
            throw new BadRequestException("unsupported market: " + market);
        }
        if (ruleType == null || ruleType.isBlank()) {
            throw new BadRequestException("ruleType required");
        }
        String rt = ruleType.trim().toUpperCase(Locale.ROOT);
        ParsedCondition parsed;
        try {
            parsed = ConditionParser.parse(rt, conditionJson);
        } catch (IllegalArgumentException e) {
            throw new BadRequestException("invalid condition: " + e.getMessage());
        }
        String sym = symbol.trim();
        if (quoteService == null) {
            throw new BadRequestException("quote snapshot unavailable");
        }
        List<Map<Object, Object>> snaps = quoteService.snapshot(mkt, List.of(sym));
        Map<Object, Object> snap = (snaps == null || snaps.isEmpty()) ? null : snaps.get(0);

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
        } else if (preClose == null && price != null && pct != null && (1.0 + pct / 100.0) > 0) {
            preClose = price / (1.0 + pct / 100.0);
        }
        out.put("currentPrice", price);
        out.put("currentPct", pct);
        out.put("currentVolume", volume);
        out.put("currentAmount", amount);

        QuoteSnapshot quoteSnapshot = toQuoteSnapshot(snap, price, preClose, volume, amount);
        EvalResult res = parsed.spec().evaluate(quoteSnapshot, mkt, sym);
        out.put("matched", res.matched());
        out.put("reason", res.reason());
        return out;
    }

    private static QuoteSnapshot toQuoteSnapshot(Map<Object, Object> snap, Double price,
                                                 Double preClose, Double volume, Double amount) {
        double last = price == null ? Double.NaN : price;
        double pc = preClose == null ? Double.NaN : preClose;
        Double high = firstNumber(snap, "high", "high_price");
        Double low = firstNumber(snap, "low", "low_price");
        boolean hasHighLow = high != null && low != null;
        if (!hasHighLow) {
            Double amplitude = firstNumber(snap, "amplitude", "amplitude_pct");
            if (amplitude != null && preClose != null && preClose > 0) {
                low = preClose;
                high = preClose * (1.0 + amplitude / 100.0);
                hasHighLow = true;
            }
        }
        long tsMs = firstLong(snap, "ts_ms", "ts", System.currentTimeMillis());
        return new QuoteSnapshot(
                last,
                pc,
                high == null ? Double.NaN : high,
                low == null ? Double.NaN : low,
                volume == null ? Double.NaN : volume,
                amount == null ? Double.NaN : amount,
                tsMs,
                hasHighLow);
    }

    private static Double firstNumber(Map<?, ?> snap, String... keys) {
        for (String key : keys) {
            if (!snap.containsKey(key)) {
                continue;
            }
            Double v = parseNumber(snap.get(key));
            if (v != null) {
                return v;
            }
        }
        return null;
    }

    private static long firstLong(Map<?, ?> snap, String k1, String k2, long fallback) {
        Double v = firstNumber(snap, k1, k2);
        return v == null ? fallback : v.longValue();
    }

    private static Double parseNumber(Object raw) {
        if (raw == null) {
            return null;
        }
        if (raw instanceof Number n) {
            return Double.isFinite(n.doubleValue()) ? n.doubleValue() : null;
        }
        String s = String.valueOf(raw).trim().replace(",", "");
        if (s.isEmpty()) {
            return null;
        }
        try {
            double d = Double.parseDouble(s);
            return Double.isFinite(d) ? d : null;
        } catch (NumberFormatException e) {
            return null;
        }
    }
}
