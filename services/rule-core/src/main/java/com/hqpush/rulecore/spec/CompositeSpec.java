package com.hqpush.rulecore.spec;

import java.util.List;
import java.util.Objects;

/**
 * 组合条件规约（Composite 模式）：以 {@code ALL}（逻辑与）或 {@code ANY}（逻辑或）
 * 递归组合子 {@link ConditionSpec} 节点，支持短路求值。
 */
public final class CompositeSpec implements ConditionSpec {

    /** 组合逻辑运算符。 */
    public enum Operator {
        ALL,
        ANY
    }

    private final Operator operator;
    private final List<ConditionSpec> children;

    private CompositeSpec(Operator operator, List<ConditionSpec> children) {
        this.operator = Objects.requireNonNull(operator, "operator");
        Objects.requireNonNull(children, "children");
        if (children.isEmpty()) {
            throw new IllegalArgumentException("composite children must not be empty");
        }
        this.children = List.copyOf(children);
    }

    /** 构造逻辑与组合规约（全部子条件命中）。 */
    public static CompositeSpec all(List<ConditionSpec> children) {
        return new CompositeSpec(Operator.ALL, children);
    }

    /** 构造逻辑或组合规约（任意子条件命中）。 */
    public static CompositeSpec any(List<ConditionSpec> children) {
        return new CompositeSpec(Operator.ANY, children);
    }

    public Operator operator() {
        return operator;
    }

    public List<ConditionSpec> children() {
        return children;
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
        if (operator == Operator.ALL) {
            for (ConditionSpec child : children) {
                if (!child.matches(snap, market, symbol)) {
                    return false;
                }
            }
            return true;
        }
        for (ConditionSpec child : children) {
            if (child.matches(snap, market, symbol)) {
                return true;
            }
        }
        return false;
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
        boolean hit = matches(snap, market, symbol);
        return EvalResult.of(hit, hit ? "composite condition matched" : "composite condition not matched");
    }
}
