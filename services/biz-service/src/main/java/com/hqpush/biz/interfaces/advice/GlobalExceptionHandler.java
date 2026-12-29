package com.hqpush.biz.interfaces.advice;

import com.hqpush.biz.application.exception.DomainException;
import com.hqpush.biz.interfaces.dto.ApiResult;
import jakarta.servlet.http.HttpServletResponse;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.dao.DataIntegrityViolationException;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.http.converter.HttpMessageNotReadableException;
import org.springframework.web.bind.MissingServletRequestParameterException;
import org.springframework.web.bind.annotation.ExceptionHandler;
import org.springframework.web.bind.annotation.ResponseStatus;
import org.springframework.web.bind.annotation.RestControllerAdvice;
import org.springframework.web.method.annotation.MethodArgumentTypeMismatchException;

import java.security.GeneralSecurityException;
import java.util.Map;

/**
 * 全局 HTTP 异常映射处理器（统一返回 {@link ApiResult} 信封与准确 HTTP 状态码）。
 */
@RestControllerAdvice
public class GlobalExceptionHandler {

    private static final Logger log = LoggerFactory.getLogger(GlobalExceptionHandler.class);

    /** 统一处理业务域异常体系（4xx/5xx 状态码、业务码与可选 Retry-After 响应头）。 */
    @ExceptionHandler(DomainException.class)
    public ResponseEntity<Map<String, Object>> handleDomain(DomainException e, HttpServletResponse resp) {
        if (e.httpStatus().is5xxServerError()) {
            log.warn("domain dependency/storage error code={} msg={}", e.code(), e.getMessage());
        }
        ResponseEntity.BodyBuilder builder = ResponseEntity.status(e.httpStatus());
        if (e.retryAfterSeconds() > 0) {
            builder.header("Retry-After", String.valueOf(e.retryAfterSeconds()));
            if (resp != null) {
                resp.setHeader("Retry-After", String.valueOf(e.retryAfterSeconds()));
            }
        }
        return builder.body(ApiResult.err(e.code(), e.getMessage()));
    }

    /** 数据库唯一约束或完整性冲突统一映射为 HTTP 409。 */
    @ExceptionHandler(DataIntegrityViolationException.class)
    @ResponseStatus(HttpStatus.CONFLICT)
    public Map<String, Object> dataIntegrityViolation(DataIntegrityViolationException e) {
        return ApiResult.err(40902, "data conflict");
    }

    /** Spring MVC 请求体反序列化失败、缺参或类型不匹配统一映射为 HTTP 400。 */
    @ExceptionHandler({
            HttpMessageNotReadableException.class,
            MissingServletRequestParameterException.class,
            MethodArgumentTypeMismatchException.class,
            IllegalArgumentException.class
    })
    @ResponseStatus(HttpStatus.BAD_REQUEST)
    public Map<String, Object> badRequest(Exception e) {
        if (e instanceof MissingServletRequestParameterException missing) {
            return ApiResult.err(40010, "missing required parameter: " + missing.getParameterName());
        }
        if (e instanceof MethodArgumentTypeMismatchException mismatch) {
            return ApiResult.err(40010, "invalid parameter: " + mismatch.getName());
        }
        if (e instanceof HttpMessageNotReadableException) {
            return ApiResult.err(40010, "malformed request body");
        }
        return ApiResult.err(40010, e.getMessage());
    }

    @ExceptionHandler(GeneralSecurityException.class)
    @ResponseStatus(HttpStatus.UNAUTHORIZED)
    public Map<String, Object> securityError(GeneralSecurityException e) {
        return ApiResult.err(40101, e.getMessage());
    }

    @ExceptionHandler(Exception.class)
    @ResponseStatus(HttpStatus.INTERNAL_SERVER_ERROR)
    public Map<String, Object> internal(Exception e) {
        log.error("unhandled error", e);
        return ApiResult.err(50000, "internal error");
    }
}
