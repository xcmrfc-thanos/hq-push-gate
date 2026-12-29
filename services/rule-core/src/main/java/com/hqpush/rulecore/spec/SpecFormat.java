package com.hqpush.rulecore.spec;

import java.util.Locale;
import java.util.regex.Pattern;

/** 规约求值说明的轻量数字格式化工具。 */
final class SpecFormat {

    private static final Pattern TRAILING_ZEROS = Pattern.compile("0+$");
    private static final Pattern TRAILING_DOT = Pattern.compile("\\.$");

    private SpecFormat() {}

    static String fmt(double v) {
        if (!Double.isFinite(v)) {
            return String.valueOf(v);
        }
        if (v == Math.rint(v)) {
            return String.format(Locale.ROOT, "%.0f", v);
        }
        String formatted = String.format(Locale.ROOT, "%.4f", v);
        String withoutZeros = TRAILING_ZEROS.matcher(formatted).replaceAll("");
        return TRAILING_DOT.matcher(withoutZeros).replaceAll("");
    }
}
