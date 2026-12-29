package com.hqpush.rulecore.spec;

import java.util.Locale;

/** 规约求值说明的轻量数字格式化工具。 */
final class SpecFormat {

    private SpecFormat() {}

    static String fmt(double v) {
        if (!Double.isFinite(v)) {
            return String.valueOf(v);
        }
        if (v == Math.rint(v)) {
            return String.format(Locale.ROOT, "%.0f", v);
        }
        return String.format(Locale.ROOT, "%.4f", v)
                .replaceAll("0+$", "")
                .replaceAll("\\.$", "");
    }
}
