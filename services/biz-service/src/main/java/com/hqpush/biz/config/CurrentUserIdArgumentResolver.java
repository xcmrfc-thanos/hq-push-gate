package com.hqpush.biz.config;

import com.hqpush.biz.application.TokenService;
import com.hqpush.biz.application.exception.DependencyUnavailableException;
import com.hqpush.biz.application.exception.UnauthorizedException;
import org.springframework.core.MethodParameter;
import org.springframework.dao.DataAccessException;
import org.springframework.stereotype.Component;
import org.springframework.web.bind.support.WebDataBinderFactory;
import org.springframework.web.context.request.NativeWebRequest;
import org.springframework.web.method.support.HandlerMethodArgumentResolver;
import org.springframework.web.method.support.ModelAndViewContainer;

/**
 * 解析 {@link CurrentUserId} 参数：校验 {@code Authorization: Bearer <access>} 并返回当前用户 ID。
 */
@Component
public class CurrentUserIdArgumentResolver implements HandlerMethodArgumentResolver {

    private final TokenService tokens;

    public CurrentUserIdArgumentResolver(TokenService tokens) {
        this.tokens = tokens;
    }

    @Override
    public boolean supportsParameter(MethodParameter parameter) {
        return parameter.hasParameterAnnotation(CurrentUserId.class)
                && String.class.equals(parameter.getParameterType());
    }

    @Override
    public Object resolveArgument(MethodParameter parameter, ModelAndViewContainer mavContainer,
                                  NativeWebRequest webRequest, WebDataBinderFactory binderFactory) {
        String authorization = webRequest == null ? null : webRequest.getHeader("Authorization");
        if (authorization == null || !authorization.startsWith("Bearer ")) {
            throw new UnauthorizedException("missing bearer token");
        }
        String token = authorization.substring(7);
        if (token.isBlank()) {
            throw new UnauthorizedException("missing bearer token");
        }
        try {
            return tokens.verify(token, "access");
        } catch (DataAccessException e) {
            throw new DependencyUnavailableException("auth dependency unavailable", e);
        } catch (Exception e) {
            throw new UnauthorizedException("invalid token");
        }
    }
}
