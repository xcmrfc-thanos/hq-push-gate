package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.AuthService;
import com.hqpush.biz.application.ApiResult;
import com.hqpush.biz.application.LoginAttemptService;
import com.hqpush.biz.application.PrivacyDependencyException;
import com.hqpush.biz.application.RateLimiter;
import com.hqpush.biz.application.RuleService;
import com.hqpush.biz.application.SecretStorageUnavailableException;
import com.hqpush.biz.application.SubscribeService;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.http.HttpStatus;
import org.springframework.web.bind.annotation.ExceptionHandler;
import org.springframework.web.bind.annotation.ResponseStatus;
import org.springframework.web.bind.annotation.RestControllerAdvice;

import java.util.Map;

/** 统一响应与错误码（docs/04 §6 + docs/11 §3 注册表：{code,msg,data}，错误响应必须带正确 HTTP status）。 */
@RestControllerAdvice
public class GlobalExceptionHandler {

    private static final Logger log = LoggerFactory.getLogger(GlobalExceptionHandler.class);

    @ExceptionHandler({RuleService.BadRequestException.class, SubscribeService.BadRequestException.class,
            IllegalArgumentException.class})
    @ResponseStatus(HttpStatus.BAD_REQUEST)
    public Map<String, Object> badRequest(Exception e) {
        return ApiResult.err(40010, e.getMessage());
    }

    /** 管理面鉴权失败（401）：区分 internal token（40103）与用户 JWT（40101）。 */
    @ExceptionHandler(AdminGuard.UnauthorizedException.class)
    @ResponseStatus(HttpStatus.UNAUTHORIZED)
    public Map<String, Object> adminUnauthorized(AdminGuard.UnauthorizedException e) {
        return ApiResult.err(e.code(), e.getMessage());
    }

    /** 已认证但非 ADMIN 角色（403）。 */
    @ExceptionHandler(AdminGuard.ForbiddenException.class)
    @ResponseStatus(HttpStatus.FORBIDDEN)
    public Map<String, Object> adminForbidden(AdminGuard.ForbiddenException e) {
        return ApiResult.err(40300, e.getMessage());
    }

    /** 账号连续失败锁定（429 + Retry-After 秒）。 */
    @ExceptionHandler(LoginAttemptService.AccountLockedException.class)
    @ResponseStatus(HttpStatus.TOO_MANY_REQUESTS)
    public Map<String, Object> accountLocked(LoginAttemptService.AccountLockedException e,
                                             jakarta.servlet.http.HttpServletResponse resp) {
        resp.setHeader("Retry-After", String.valueOf(e.retryAfterSeconds()));
        return ApiResult.err(42901, e.getMessage());
    }

    /** 账号/手机号限流（429 + Retry-After 秒，docs/11 §3.3）。 */
    @ExceptionHandler(RateLimiter.RateLimitExceededException.class)
    @ResponseStatus(HttpStatus.TOO_MANY_REQUESTS)
    public Map<String, Object> rateLimited(RateLimiter.RateLimitExceededException e,
                                           jakarta.servlet.http.HttpServletResponse resp) {
        resp.setHeader("Retry-After", String.valueOf(e.retryAfterSeconds()));
        return ApiResult.err(42901, e.getMessage());
    }

    @ExceptionHandler({AuthService.UnauthorizedException.class, java.security.GeneralSecurityException.class})
    @ResponseStatus(HttpStatus.UNAUTHORIZED)
    public Map<String, Object> unauthorized(Exception e) {
        return ApiResult.err(40101, e.getMessage());
    }

    /** 超出套餐订阅配额（docs/11 §3 注册表 42910，HTTP 429；原误入 503 兜底）。
     *  配额为非周期重置的硬上限，Retry-After 给保守小时级退避（客户端可升级/退订后重试）。 */
    @ExceptionHandler({RuleService.QuotaExceededException.class, SubscribeService.QuotaExceededException.class})
    @ResponseStatus(HttpStatus.TOO_MANY_REQUESTS)
    public Map<String, Object> quotaExceeded(Exception e, jakarta.servlet.http.HttpServletResponse resp) {
        resp.setHeader("Retry-After", "3600");
        return ApiResult.err(42910, e.getMessage());
    }

    /** 套餐不含该渠道权限（如免费用户要短信；docs/11 §3 注册表 40310，HTTP 403）。 */
    @ExceptionHandler(SubscribeService.SmsNotAllowedException.class)
    @ResponseStatus(HttpStatus.FORBIDDEN)
    public Map<String, Object> smsNotAllowed(Exception e) {
        return ApiResult.err(40310, e.getMessage());
    }

    /** 密文主密钥未配置（prod fail-closed，docs/11 §3 50311）。 */
    @ExceptionHandler(SecretStorageUnavailableException.class)
    @ResponseStatus(HttpStatus.SERVICE_UNAVAILABLE)
    public Map<String, Object> secretStorageUnavailable(SecretStorageUnavailableException e) {
        log.error("secret storage unavailable: {}", e.getMessage());
        return ApiResult.err(50311, e.getMessage());
    }

    /** 账号导出/注销依赖的 notify 内部用户数据接口不可用（50300）。 */
    @ExceptionHandler(PrivacyDependencyException.class)
    @ResponseStatus(HttpStatus.SERVICE_UNAVAILABLE)
    public Map<String, Object> privacyDependency(PrivacyDependencyException e) {
        log.warn("privacy dependency unavailable: {}", e.getMessage());
        return ApiResult.err(50300, e.getMessage());
    }

    /** 注册用户名唯一键冲突（HTTP 409）。 */
    @ExceptionHandler(AuthService.ConflictException.class)
    @ResponseStatus(HttpStatus.CONFLICT)
    public Map<String, Object> conflict(Exception e) {
        return ApiResult.err(40902, e.getMessage());
    }

    /** Redis 等认证依赖不可用（HTTP 503，不当作 JWT 非法 401）。 */
    @ExceptionHandler(AuthController.DependencyUnavailableException.class)
    @ResponseStatus(HttpStatus.SERVICE_UNAVAILABLE)
    public Map<String, Object> authDependencyUnavailable(Exception e) {
        log.warn("auth dependency unavailable: {}", e.getMessage());
        return ApiResult.err(50300, e.getMessage());
    }

    @ExceptionHandler({RuleService.NotFoundException.class, SubscribeService.NotFoundException.class})
    @ResponseStatus(HttpStatus.NOT_FOUND)
    public Map<String, Object> notFound(Exception e) {
        return ApiResult.err(40401, e.getMessage());
    }

    @ExceptionHandler(Exception.class)
    @ResponseStatus(HttpStatus.INTERNAL_SERVER_ERROR)
    public Map<String, Object> internal(Exception e) {
        log.error("unhandled error", e);
        return ApiResult.err(50000, "internal error");
    }
}
