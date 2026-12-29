package com.hqpush.biz.config;

import com.hqpush.biz.application.TokenService;
import com.hqpush.biz.application.exception.DependencyUnavailableException;
import com.hqpush.biz.application.exception.UnauthorizedException;
import org.junit.jupiter.api.Test;
import org.springframework.core.MethodParameter;
import org.springframework.dao.DataAccessResourceFailureException;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.web.context.request.ServletWebRequest;

import java.lang.reflect.Method;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/** CurrentUserId 参数解析单测：零 interfaces 反向依赖，校验 Bearer JWT 与依赖异常语义。 */
class CurrentUserIdArgumentResolverTest {

    @SuppressWarnings("unused")
    static class Handler {
        void withUser(@CurrentUserId String userId) {}
        void withoutAnnotation(String userId) {}
        void wrongType(@CurrentUserId Integer userId) {}
    }

    private MethodParameter param(String method, Class<?> type) throws Exception {
        Method m = Handler.class.getDeclaredMethod(method, type);
        return new MethodParameter(m, 0);
    }

    @Test
    void supportsOnlyAnnotatedStringParameter() throws Exception {
        CurrentUserIdArgumentResolver resolver = new CurrentUserIdArgumentResolver(mock(TokenService.class));
        assertTrue(resolver.supportsParameter(param("withUser", String.class)));
        assertFalse(resolver.supportsParameter(param("withoutAnnotation", String.class)));
        assertFalse(resolver.supportsParameter(param("wrongType", Integer.class)));
    }

    @Test
    void resolvesBearerTokenToUserId() throws Exception {
        TokenService tokens = mock(TokenService.class);
        when(tokens.verify("access-token", "access")).thenReturn("uid-1");
        CurrentUserIdArgumentResolver resolver = new CurrentUserIdArgumentResolver(tokens);
        MockHttpServletRequest req = new MockHttpServletRequest();
        req.addHeader("Authorization", "Bearer access-token");

        assertEquals("uid-1", resolver.resolveArgument(param("withUser", String.class), null,
                new ServletWebRequest(req), null));
        verify(tokens).verify("access-token", "access");
    }

    @Test
    void rejectsMissingOrMalformedAuthorization() throws Exception {
        TokenService tokens = mock(TokenService.class);
        CurrentUserIdArgumentResolver resolver = new CurrentUserIdArgumentResolver(tokens);

        for (String header : new String[]{null, "Basic abc", "Bearer "}) {
            MockHttpServletRequest req = new MockHttpServletRequest();
            if (header != null) {
                req.addHeader("Authorization", header);
            }
            assertThrows(UnauthorizedException.class,
                    () -> resolver.resolveArgument(param("withUser", String.class), null,
                            new ServletWebRequest(req), null));
        }
        verifyNoInteractions(tokens);
    }

    @Test
    void invalidTokenBecomesUnauthorizedAndRedisFailureBecomesDependencyUnavailable() throws Exception {
        TokenService tokens = mock(TokenService.class);
        when(tokens.verify("bad", "access")).thenThrow(new IllegalArgumentException("bad token"));
        when(tokens.verify("down", "access")).thenThrow(new DataAccessResourceFailureException("redis down"));
        CurrentUserIdArgumentResolver resolver = new CurrentUserIdArgumentResolver(tokens);

        MockHttpServletRequest reqBad = new MockHttpServletRequest();
        reqBad.addHeader("Authorization", "Bearer bad");
        assertThrows(UnauthorizedException.class,
                () -> resolver.resolveArgument(param("withUser", String.class), null,
                        new ServletWebRequest(reqBad), null));

        MockHttpServletRequest reqDown = new MockHttpServletRequest();
        reqDown.addHeader("Authorization", "Bearer down");
        assertThrows(DependencyUnavailableException.class,
                () -> resolver.resolveArgument(param("withUser", String.class), null,
                        new ServletWebRequest(reqDown), null));
    }
}
