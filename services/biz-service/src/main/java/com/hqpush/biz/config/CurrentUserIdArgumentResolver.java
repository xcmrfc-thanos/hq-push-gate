package com.hqpush.biz.config;

import com.hqpush.biz.application.AuthService;
import com.hqpush.biz.application.TokenService;
import com.hqpush.biz.interfaces.AuthController;
import org.springframework.core.MethodParameter;
import org.springframework.dao.DataAccessException;
import org.springframework.stereotype.Component;
import org.springframework.web.bind.support.WebDataBinderFactory;
import org.springframework.web.context.request.NativeWebRequest;
import org.springframework.web.method.support.HandlerMethodArgumentResolver;
import org.springframework.web.method.support.ModelAndViewContainer;

/**
 * 解析 {@link CurrentUserId} 参数：校验 Authorization: Bearer access token 并返回 uid。
 * 供各 Controller 彻底摆脱对同级 AuthController 的注入依赖（消除上帝依赖）。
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
            throw new AuthService.UnauthorizedException("missing bearer token");
        }
        String token = authorization.substring(7);
        if (token.isBlank()) {
            throw new AuthService.UnauthorizedException("missing bearer token");
        }
        try {
            return tokens.verify(token, "access");
        } catch (DataAccessException e) {
            throw new AuthController.DependencyUnavailableException("auth dependency unavailable");
        } catch (Exception e) {
            throw new AuthService.UnauthorizedException("invalid token");
        }
    }
}
