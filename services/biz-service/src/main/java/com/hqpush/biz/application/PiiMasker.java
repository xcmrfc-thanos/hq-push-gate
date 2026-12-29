package com.hqpush.biz.application;

/**
 * 个人敏感信息脱敏工具（用于日志、审计与管理端列表展示）。
 *
 * <p>手机号保留前 3 位与后 4 位（{@code 138****8000}），邮箱保留本地首字符与完整域名（{@code a***@example.com}）。</p>
 */
public final class PiiMasker {

    private PiiMasker() {
    }

    public static String maskPhone(String phone) {
        if (phone == null) {
            return "";
        }
        String s = phone.trim();
        if (s.isEmpty()) {
            return "";
        }
        if (s.length() >= 7) {
            return s.substring(0, 3) + "****" + s.substring(s.length() - 4);
        }
        if (s.length() >= 4) {
            return "***" + s.substring(s.length() - 2);
        }
        return "***";
    }

    public static String maskEmail(String email) {
        if (email == null) {
            return "";
        }
        String s = email.trim();
        if (s.isEmpty()) {
            return "";
        }
        int at = s.lastIndexOf('@');
        if (at <= 0 || at == s.length() - 1) {
            return "***";
        }
        String local = s.substring(0, at);
        String domain = s.substring(at + 1);
        if (local.length() <= 1) {
            return "*@" + domain;
        }
        return local.charAt(0) + "***@" + domain;
    }

    /** 自动识别邮箱或手机号并执行脱敏。 */
    public static String mask(String value) {
        if (value == null || value.isBlank()) {
            return "";
        }
        String s = value.trim();
        if (s.contains("@")) {
            return maskEmail(s);
        }
        if (s.matches(".*\\d{7,}.*")) {
            return maskPhone(s);
        }
        return "***";
    }
}
