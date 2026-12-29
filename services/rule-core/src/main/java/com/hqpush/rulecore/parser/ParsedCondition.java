package com.hqpush.rulecore.parser;

import com.fasterxml.jackson.databind.node.ObjectNode;
import com.hqpush.rulecore.spec.ConditionSpec;
import com.hqpush.rulecore.spec.LifecyclePolicy;

/**
 * 已校验并编译的规则条件产物，包含不可变求值 AST、生命周期策略与规范 JSON。
 *
 * @param spec      编译后的不可变条件规约
 * @param lifecycle 叠加生命周期策略（once / session / expire_at）
 * @param canonical 规范化后的条件 JSON 对象（供入库与消息下发）
 */
public record ParsedCondition(
        ConditionSpec spec,
        LifecyclePolicy lifecycle,
        ObjectNode canonical) {

    /** 返回规范化 JSON 字符串。 */
    public String canonicalJson() {
        return canonical.toString();
    }
}
