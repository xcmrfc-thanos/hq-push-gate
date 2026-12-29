package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.DeveloperService;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.domain.DeveloperConfig;
import com.hqpush.biz.interfaces.dto.ApiResult;
import com.hqpush.biz.interfaces.dto.DeveloperDtos;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

import java.util.Map;

/**
 * 开放平台开发者接入配置接口（{@code /api/v1/developer}）。
 *
 * <p>未开通配置时 {@code GET /config} 返回 HTTP 404；{@code app_secret} 仅在创建与轮换时单次下发。</p>
 */
@RestController
@RequestMapping("/api/v1/developer")
public class DeveloperController {

    private final DeveloperService devs;

    public DeveloperController(DeveloperService devs) {
        this.devs = devs;
    }

    @GetMapping("/config")
    public Map<String, Object> get(@CurrentUserId String userId) {
        DeveloperConfig c = devs.getByUser(userId);
        if (c == null) {
            throw new NotFoundException("developer config not found");
        }
        boolean hasSecret = c.getAppSecret() != null && !c.getAppSecret().isBlank();
        return ApiResult.ok(Map.of(
                "access_key", c.getAccessKey(),
                "app_secret", hasSecret ? "********" : "",
                "has_secret", hasSecret,
                "push_mode", c.getPushMode()));
    }

    @PostMapping("/config")
    public Map<String, Object> create(@CurrentUserId String userId,
                                      @RequestBody(required = false) DeveloperDtos.CreateDeveloperRequest body) {
        String pushMode = body == null ? null : body.pushMode();
        DeveloperService.Issued issued = devs.create(userId, pushMode);
        return ApiResult.ok(Map.of(
                "access_key", issued.cfg().getAccessKey(),
                "app_secret", issued.plainSecret(),
                "push_mode", issued.cfg().getPushMode()));
    }

    @PostMapping("/config/rotate")
    public Map<String, Object> rotate(@CurrentUserId String userId) {
        DeveloperService.Issued issued = devs.rotate(userId);
        return ApiResult.ok(Map.of(
                "access_key", issued.cfg().getAccessKey(),
                "app_secret", issued.plainSecret()));
    }

    @PutMapping("/config/push")
    public Map<String, Object> updatePush(@CurrentUserId String userId,
                                          @RequestBody DeveloperDtos.UpdatePushModeRequest body) {
        devs.updatePush(userId, body == null ? null : body.pushMode());
        return ApiResult.ok();
    }
}
