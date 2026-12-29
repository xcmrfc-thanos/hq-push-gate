package com.hqpush.rulecore.spec;

/**
 * 窗口脉冲涨跌幅规约：基于调用方维护的窗口基准价 {@code refPrice} 比较短时涨跌幅。
 */
public final class SpikeSpec implements ConditionSpec {

    private final String direction;
    private final double thresholdPct;
    private final double refPrice;

    /** 构造无状态脉冲规约（调用 {@link #matches(double, double)} 传入基准价与最新价）。 */
    public SpikeSpec(String direction, double thresholdPct) {
        this(direction, thresholdPct, Double.NaN);
    }

    /** 构造绑定窗口基准价的脉冲规约（可直接通过 {@link ConditionSpec} 接口求值）。 */
    public SpikeSpec(String direction, double thresholdPct, double refPrice) {
        this.direction = direction == null || direction.isBlank() ? "both" : direction;
        this.thresholdPct = thresholdPct;
        this.refPrice = refPrice;
    }

    public String direction() {
        return direction;
    }

    public double thresholdPct() {
        return thresholdPct;
    }

    public double refPrice() {
        return refPrice;
    }

    /** 绑定新的窗口基准价并返回不可变副本。 */
    public SpikeSpec withRefPrice(double newRefPrice) {
        return new SpikeSpec(direction, thresholdPct, newRefPrice);
    }

    /** 纯布尔脉冲判定：基准价无效（<=0 或非有限数）时返回 false。 */
    public boolean matches(double basePrice, double last) {
        if (!Double.isFinite(basePrice) || !Double.isFinite(last) || basePrice <= 0) {
            return false;
        }
        double pct = (last - basePrice) / basePrice * 100.0;
        return switch (direction) {
            case "up" -> pct >= thresholdPct;
            case "down" -> pct <= -thresholdPct;
            default -> Math.abs(pct) >= thresholdPct;
        };
    }

    /** 带说明的脉冲判定。 */
    public EvalResult evaluate(double basePrice, double last) {
        if (!Double.isFinite(basePrice) || basePrice <= 0) {
            return EvalResult.of(false, "missing or invalid spike refPrice");
        }
        if (!Double.isFinite(last)) {
            return EvalResult.of(false, "missing snapshot field: last");
        }
        double pct = (last - basePrice) / basePrice * 100.0;
        boolean hit = matches(basePrice, last);
        String reason = switch (direction) {
            case "up" -> "spike pct " + SpecFormat.fmt(pct) + (hit ? " >= " : " < ")
                    + SpecFormat.fmt(thresholdPct) + "%";
            case "down" -> "spike pct " + SpecFormat.fmt(pct) + (hit ? " <= " : " > ")
                    + "-" + SpecFormat.fmt(thresholdPct) + "%";
            default -> "abs(spike pct) " + SpecFormat.fmt(Math.abs(pct))
                    + (hit ? " >= " : " < ") + SpecFormat.fmt(thresholdPct) + "%";
        };
        return EvalResult.of(hit, reason);
    }

    @Override
    public boolean matches(QuoteSnapshot snap) {
        return snap != null && matches(refPrice, snap.last());
    }

    @Override
    public EvalResult evaluate(QuoteSnapshot snap) {
        if (snap == null) {
            return EvalResult.of(false, "no quote snapshot");
        }
        return evaluate(refPrice, snap.last());
    }
}
