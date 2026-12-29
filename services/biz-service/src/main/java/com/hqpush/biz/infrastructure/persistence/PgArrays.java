package com.hqpush.biz.infrastructure.persistence;

import java.util.Collection;

/**
 * PostgreSQL 数组字面量序列化工具（用于 {@code = ANY(CAST(#{arr} AS text[]|uuid[]))} 批量查询）。
 */
public final class PgArrays {

    private PgArrays() {
    }

    /** 将字符串集合格式化为 PostgreSQL {@code {"a","b"}} 数组字面量并转义反斜杠与双引号。 */
    public static String toTextArray(Collection<String> values) {
        if (values == null || values.isEmpty()) {
            return "{}";
        }
        StringBuilder sb = new StringBuilder("{");
        boolean first = true;
        for (String raw : values) {
            if (!first) {
                sb.append(',');
            }
            first = false;
            String escaped = raw.replace("\\", "\\\\").replace("\"", "\\\"");
            sb.append('"').append(escaped).append('"');
        }
        return sb.append('}').toString();
    }
}
