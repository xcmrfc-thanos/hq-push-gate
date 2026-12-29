package com.hqpush.rulecore.spec;

import com.hqpush.rulecore.policy.BoardLimitPolicy;

import java.util.Objects;

/**
 * 涨跌幅与板块涨跌停规则规约（依赖 {@link BoardLimitPolicy} 策略）。
 *
 * <p>支持标准涨跌幅（{@code up}/{@code down}/{@code both}）、A 股板块涨跌停（含 ST 5%、0.01 元
 * 报价单位容差，以及 {@code limit=true + direction="both"} 双向涨跌停判定）与脉冲窗口元数据。</p>
 */
public final class PctChangeSpec implements ConditionSpec {

    private final Double threshold;
    private final String direction;
    private final boolean limit;
    private final boolean st;
    private final Integer windowSec;
    private final BoardLimitPolicy boardLimitPolicy;

    /** 使用默认 A 股板块策略构造涨跌幅规约。 */
    public PctChangeSpec(
            Double threshold, String direction, boolean limit, boolean st, Integer windowSec) {
        this(threshold, direction, limit, st, windowSec, BoardLimitPolicy.DEFAULT);
    }

    /** 使用自定义 {@link BoardLimitPolicy} 构造涨跌幅规约。 */
    public PctChangeSpec(
            Double threshold,
            String direction,
            boolean limit,
            boolean st,
            Integer windowSec,
            BoardLimitPolicy boardLimitPolicy) {
        this.threshold = threshold;
        this.direction = (direction == null || direction.isBlank()) ? "both" : direction;
        this.limit = limit;
        this.st = st;
        this.windowSec = windowSec;
        this.boardLimitPolicy = Objects.requireNonNull(boardLimitPolicy, "boardLimitPolicy");
    }

    public Double threshold() {
        return threshold;
    }

    public String direction() {
        return direction;
    }

    public boolean limit() {
        return limit;
    }

    public boolean st() {
        return st;
    }

    public Integer windowSec() {
        return windowSec;
    }

    /** 是否为带窗口秒数的短时脉冲规则。 */
    public boolean isSpike() {
        return windowSec != null && windowSec > 0;
    }

    /** 转为对应脉冲规约（供窗口状态机使用）。 */
    public SpikeSpec toSpikeSpec() {
        return new SpikeSpec(direction, threshold == null ? 0.0 : threshold);
    }

    @Override
    public boolean matches(QuoteSnapshot snap) {
        return matches(snap, "A_SHARE", null);
    }

    @Override
    public boolean matches(QuoteSnapshot snap, String market, String symbol) {
        if (snap == null || !snap.hasValidPreClose()) {
            return false;
        }
        if (limit) {
            double limitPct = boardLimitPolicy.limitPct(market, symbol, st);
            if (limitPct <= 0) {
                return false;
            }
            double th = boardLimitPolicy.resolveThreshold(threshold, market, symbol, st);
            boolean hitUp = boardLimitPolicy.isLimitUp(snap.last(), snap.preClose(), th);
            boolean hitDown = boardLimitPolicy.isLimitDown(snap.last(), snap.preClose(), th);
            return switch (direction) {
                case "up" -> hitUp;
                case "down" -> hitDown;
                default -> hitUp || hitDown;
            };
        }
        if (threshold == null) {
            return false;
        }
        double pct = snap.pctChange();
        return switch (direction) {
            case "up" -> pct >= threshold;
            case "down" -> pct <= -threshold;
            default -> Math.abs(pct) >= threshold;
        };
    }

    @Override
    public EvalResult evaluate(QuoteSnapshot snap) {
        return evaluate(snap, "A_SHARE", null);
    }

    @Override
    public EvalResult evaluate(QuoteSnapshot snap, String market, String symbol) {
        if (snap == null || !snap.hasValidPreClose()) {
            return EvalResult.of(false, "missing snapshot field: preClose/last");
        }
        double pct = snap.pctChange();
        if (limit) {
            double limitPct = boardLimitPolicy.limitPct(market, symbol, st);
            if (limitPct <= 0) {
                return EvalResult.of(false, "limit rule only applies to A_SHARE");
            }
            double th = boardLimitPolicy.resolveThreshold(threshold, market, symbol, st);
            boolean hit = matches(snap, market, symbol);
            String reason = switch (direction) {
                case "up" -> "pct " + SpecFormat.fmt(pct) + "% vs limit up " + SpecFormat.fmt(th) + "%";
                case "down" -> "pct " + SpecFormat.fmt(pct) + "% vs limit down -" + SpecFormat.fmt(th) + "%";
                default -> "pct " + SpecFormat.fmt(pct) + "% vs limit +/-" + SpecFormat.fmt(th) + "%";
            };
            return EvalResult.of(hit, reason);
        }
        if (threshold == null) {
            return EvalResult.of(false, "missing condition field: threshold");
        }
        boolean hit = matches(snap, market, symbol);
        String reason = switch (direction) {
            case "up" -> "pct " + SpecFormat.fmt(pct) + (hit ? " >= " : " < ") + SpecFormat.fmt(threshold) + "%";
            case "down" -> "pct " + SpecFormat.fmt(pct) + (hit ? " <= " : " > ") + "-" + SpecFormat.fmt(threshold) + "%";
            default -> "abs(pct) " + SpecFormat.fmt(Math.abs(pct))
                    + (hit ? " >= " : " < ") + SpecFormat.fmt(threshold) + "%";
        };
        return EvalResult.of(hit, reason);
    }
}
