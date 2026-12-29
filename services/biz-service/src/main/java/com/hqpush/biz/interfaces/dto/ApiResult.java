package com.hqpush.biz.interfaces.dto;

import java.util.Collections;
import java.util.Map;

/**
 * 统一 HTTP JSON 响应信封（成功 {@code {code:0, msg:"ok", data}}，失败 {@code {code, msg}}）。
 */
public final class ApiResult {

    private ApiResult() {
    }

    public static Map<String, Object> ok(Object data) {
        return Map.of(
                "code", 0,
                "msg", "ok",
                "data", data == null ? Collections.emptyMap() : data);
    }

    public static Map<String, Object> ok() {
        return ok(null);
    }

    public static Map<String, Object> err(int code, String msg) {
        return Map.of("code", code, "msg", msg == null ? "error" : msg);
    }
}
