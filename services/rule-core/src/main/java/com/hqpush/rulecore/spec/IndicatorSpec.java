package com.hqpush.rulecore.spec;

import com.hqpush.rulecore.policy.BoardLimitPolicy;

import java.util.Objects;

/**
 * 实时指标类规则规约：覆盖 {@code VOLUME}、{@code AMOUNT}、{@code PCT_RANGE}、
 * {@code AMPLITUDE} 与 {@code LIMIT_UP}。
 */
public final class IndicatorSpec implements ConditionSpec {

    /** 支持的实时指标类型。 */
    public enum Kind {
        VOLUME,
        AMOUNT,
        PCT_RANGE,
        AMPLITUDE,
        LIMIT_UP
    }

    private final Kind kind;
    private final String op;
    private final Double primaryValue;
    private final double secondaryValue;
    private final String direction;
    private final boolean st;
    private final BoardLimitPolicy boardLimitPolicy;

    private IndicatorSpec(
            Kind kind,
            String op,
            Double primaryValue,
            double secondaryValue,
            String direction,
            boolean st,
            BoardLimitPolicy boardLimitPolicy) {
        this.kind = Objects.requireNonNull(kind, "kind");
        this.op = op;
        this.primaryValue = primaryValue;
        this.secondaryValue = secondaryValue;
        this.direction = direction;
        this.st = st;
        this.boardLimitPolicy = Objects.requireNonNull(boardLimitPolicy, "boardLimitPolicy");
    }

    /** 构造实时成交量条件（支持 op='>' 或 '<'）。 */
    public static IndicatorSpec volume(String op, double value) {
        return new IndicatorSpec(Kind.VOLUME, op, value, 0, null, false, BoardLimitPolicy.DEFAULT);
    }

    /** 构造实时成交额条件（op='>'）。 */
    public static IndicatorSpec amount(double value) {
        return new IndicatorSpec(Kind.AMOUNT, ">", value, 0, null, false, BoardLimitPolicy.DEFAULT);
    }

    /** 构造涨跌幅区间条件（可选 direction：up / down / both）。 */
    public static IndicatorSpec pctRange(double lowPct, double highPct, String direction) {
        String dir = (direction == null || direction.isBlank()) ? "both" : direction;
        return new IndicatorSpec(Kind.PCT_RANGE, null, lowPct, highPct, dir, false, BoardLimitPolicy.DEFAULT);
    }

    /** 构造实时振幅条件（规范 op='>'，字段 value）。 */
    public static IndicatorSpec amplitude(String op, double value) {
        String effectiveOp = (op == null || op.isBlank()) ? ">" : op;
        return new IndicatorSpec(Kind.AMPLITUDE, effectiveOp, value, 0, null, false, BoardLimitPolicy.DEFAULT);
    }

    /** 构造显式涨停条件（使用默认 A 股板块策略）。 */
    public static IndicatorSpec limitUp(Double threshold, boolean st) {
        return limitUp(threshold, st, BoardLimitPolicy.DEFAULT);
    }

    /** 构造显式涨停条件（注入自定义板块涨跌停策略）。 */
    public static IndicatorSpec limitUp(Double threshold, boolean st, BoardLimitPolicy policy) {
        return new IndicatorSpec(Kind.LIMIT_UP, null, threshold, 0, null, st, policy);
    }

    public Kind kind() {
        return kind;
    }

    @Override
    public boolean matches(QuoteSnapshot snap) {
        return matches(snap, "A_SHARE", null);
    }

    @Override
    public boolean matches(QuoteSnapshot snap, String market, String symbol) {
        if (snap == null) {
            return false;
        }
        return switch (kind) {
            case VOLUME -> Double.isFinite(snap.volume()) && matchVolume(snap.volume());
            case AMOUNT -> Double.isFinite(snap.amount()) && ">".equals(op) && snap.amount() > primaryValue;
            case PCT_RANGE -> snap.hasValidPreClose() && matchPctRange(snap.pctChange());
            case AMPLITUDE -> snap.hasValidPreClose() && matchAmplitude(snap.amplitude());
            case LIMIT_UP -> matchLimitUp(snap, market, symbol);
        };
    }

    @Override
    public EvalResult evaluate(QuoteSnapshot snap) {
        return evaluate(snap, "A_SHARE", null);
    }

    @Override
    public EvalResult evaluate(QuoteSnapshot snap, String market, String symbol) {
        if (snap == null) {
            return EvalResult.of(false, "no quote snapshot");
        }
        return switch (kind) {
            case VOLUME -> {
                if (!Double.isFinite(snap.volume())) {
                    yield EvalResult.of(false, "missing snapshot field: volume");
                }
                boolean gt = ">".equals(op);
                boolean hit = matchVolume(snap.volume());
                yield EvalResult.of(hit, "volume " + SpecFormat.fmt(snap.volume())
                        + (gt ? (hit ? " > " : " <= ") : (hit ? " < " : " >= "))
                        + SpecFormat.fmt(primaryValue));
            }
            case AMOUNT -> {
                if (!Double.isFinite(snap.amount())) {
                    yield EvalResult.of(false, "missing snapshot field: amount");
                }
                boolean hit = snap.amount() > primaryValue;
                yield EvalResult.of(hit, "amount " + SpecFormat.fmt(snap.amount())
                        + (hit ? " > " : " <= ") + SpecFormat.fmt(primaryValue));
            }
            case PCT_RANGE -> {
                if (!snap.hasValidPreClose()) {
                    yield EvalResult.of(false, "missing snapshot field: preClose/last");
                }
                double pct = snap.pctChange();
                boolean hit = matchPctRange(pct);
                yield EvalResult.of(hit, "pct " + SpecFormat.fmt(pct) + (hit ? " in [" : " outside [")
                        + SpecFormat.fmt(primaryValue) + ", " + SpecFormat.fmt(secondaryValue) + "]");
            }
            case AMPLITUDE -> {
                if (!snap.hasValidPreClose()) {
                    yield EvalResult.of(false, "missing snapshot field: preClose/last");
                }
                double amp = snap.amplitude();
                boolean hit = matchAmplitude(amp);
                yield EvalResult.of(hit, "amplitude " + SpecFormat.fmt(amp) + "% "
                        + op + " " + SpecFormat.fmt(primaryValue) + "%");
            }
            case LIMIT_UP -> evalLimitUp(snap, market, symbol);
        };
    }

    private boolean matchVolume(double volume) {
        if (">".equals(op)) {
            return volume > primaryValue;
        }
        return "<".equals(op) && volume < primaryValue;
    }

    private boolean matchPctRange(double pct) {
        if (pct < primaryValue || pct > secondaryValue) {
            return false;
        }
        if ("up".equals(direction)) {
            return pct >= 0;
        }
        return !"down".equals(direction) || pct <= 0;
    }

    private boolean matchAmplitude(double amplitude) {
        return switch (op) {
            case ">" -> amplitude > primaryValue;
            case ">=" -> amplitude >= primaryValue;
            case "<" -> amplitude < primaryValue;
            case "<=" -> amplitude <= primaryValue;
            default -> false;
        };
    }

    private boolean matchLimitUp(QuoteSnapshot snap, String market, String symbol) {
        if (!snap.hasValidPreClose()) {
            return false;
        }
        double limitPct = boardLimitPolicy.limitPct(market, symbol, st);
        if (limitPct <= 0) {
            return false;
        }
        double th = boardLimitPolicy.resolveThreshold(primaryValue, market, symbol, st);
        return boardLimitPolicy.isLimitUp(snap.last(), snap.preClose(), th);
    }

    private EvalResult evalLimitUp(QuoteSnapshot snap, String market, String symbol) {
        double limitPct = boardLimitPolicy.limitPct(market, symbol, st);
        if (limitPct <= 0) {
            return EvalResult.of(false, "LIMIT_UP only applies to A_SHARE");
        }
        if (!snap.hasValidPreClose()) {
            return EvalResult.of(false, "missing snapshot field: preClose/last");
        }
        double th = boardLimitPolicy.resolveThreshold(primaryValue, market, symbol, st);
        boolean hit = boardLimitPolicy.isLimitUp(snap.last(), snap.preClose(), th);
        return EvalResult.of(hit, "pct " + SpecFormat.fmt(snap.pctChange())
                + "% vs limit_up " + SpecFormat.fmt(th) + "%");
    }
}
