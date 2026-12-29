package com.hqpush.biz.interfaces.dto;

import java.util.Date;

/**
 * 商业化套餐与用户联系方式绑定接口 DTO 集合（Java 21 Record）。
 */
public final class CommerceDtos {

    private CommerceDtos() {
    }

    public record BindEmailRequest(String email) {
    }

    public record BindPhoneRequest(String phone) {
    }

    public record PlanResponse(String userId, String planType, Date expireTime,
                               int h5MaxSub, int apiMaxSub, boolean allowSms,
                               String channelDefault) {
    }
}
