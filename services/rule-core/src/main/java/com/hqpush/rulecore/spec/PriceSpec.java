package com.hqpush.rulecore.spec;

import java.util.Objects;

/**
 * 价格类规则规约：支持 {@code ABOVE}、{@code BELOW} 与闭区间 {@code RANGE}。
 */
public final class PriceSpec implements ConditionSpec {

    /** 价格比较模式。 */
    public enum Mode {
        ABOVE,
        BELOW,
        RANGE
    }

    private final Mode mode;
    private final double low;
    private final double high;

    private PriceSpec(Mode mode, double low, double high) {
        this.mode = Objects.requireNonNull(mode, "mode");
        this.low = low;
        this.high = high;
    }

    /** 构造最新价高于阈值条件。 */
    public static PriceSpec above(double threshold) {
        return new PriceSpec(Mode.ABOVE, threshold, threshold);
    }

    /** 构造最新价低于阈值条件。 */
    public static PriceSpec below(double threshold) {
        return new PriceSpec(Mode.BELOW, threshold, threshold);
    }

    /** 构造最新价落入闭区间 {@code [low, high]} 的条件。 */
    public static PriceSpec range(double low, double high) {
        return new PriceSpec(Mode.RANGE, low, high);
    }

    public Mode mode() {
        return mode;
    }

    public double threshold() {
        return low;
    }

    public double low() {
        return low;
    }

    public double high() {
        return high;
    }

    @Override
    public boolean matches(QuoteSnapshot snap) {
        if (snap == null || !snap.hasValidPrice()) {
            return false;
        }
        return switch (mode) {
            case ABOVE -> snap.last() > low;
            case BELOW -> snap.last() < low;
            case RANGE -> snap.last() >= low && snap.last() <= high;
        };
    }

    @Override
    public EvalResult evaluate(QuoteSnapshot snap) {
        if (snap == null || !snap.hasValidPrice()) {
            return EvalResult.of(false, "missing snapshot field: last");
        }
        boolean hit = matches(snap);
        String reason = switch (mode) {
            case ABOVE -> "last " + SpecFormat.fmt(snap.last())
                    + (hit ? " > " : " <= ") + "threshold " + SpecFormat.fmt(low);
            case BELOW -> "last " + SpecFormat.fmt(snap.last())
                    + (hit ? " < " : " >= ") + "threshold " + SpecFormat.fmt(low);
            case RANGE -> "last " + SpecFormat.fmt(snap.last())
                    + (hit ? " in [" : " outside [")
                    + SpecFormat.fmt(low) + ", " + SpecFormat.fmt(high) + "]";
        };
        return EvalResult.of(hit, reason);
    }
}
