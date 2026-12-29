package com.hqpush.rulecore.spec;

/**
 * 规则条件规约接口（Specification 模式，参见 {@code docs/architecture/07-adr.md}）。
 *
 * <p>每个已编译的条件 AST 节点实现此接口，支持带诊断说明的 {@link #evaluate(QuoteSnapshot)}
 * 以及高频实时路径的零字符串分配 {@link #matches(QuoteSnapshot)}。</p>
 */
public interface ConditionSpec {

    /** 对给定行情快照求值并返回命中结果与说明。 */
    EvalResult evaluate(QuoteSnapshot snap);

    /** 高频纯布尔匹配入口；子类应覆写以避免字符串分配。 */
    default boolean matches(QuoteSnapshot snap) {
        return evaluate(snap).matched();
    }

    /** 在显式市场与标的代码上下文下求值（用于板块涨跌停等依赖标的上下文的条件）。 */
    default EvalResult evaluate(QuoteSnapshot snap, String market, String symbol) {
        return evaluate(snap);
    }

    /** 在显式市场与标的代码上下文下执行纯布尔匹配。 */
    default boolean matches(QuoteSnapshot snap, String market, String symbol) {
        return matches(snap);
    }
}
