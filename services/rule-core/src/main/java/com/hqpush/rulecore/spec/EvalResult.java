package com.hqpush.rulecore.spec;

/**
 * 带可读说明的规则求值结果（供规则试算与诊断展示）。
 *
 * @param matched 是否命中规则条件
 * @param reason  简洁英文判定说明
 */
public record EvalResult(boolean matched, String reason) {

    /** 工厂方法，构造求值结果。 */
    public static EvalResult of(boolean matched, String reason) {
        return new EvalResult(matched, reason);
    }
}
