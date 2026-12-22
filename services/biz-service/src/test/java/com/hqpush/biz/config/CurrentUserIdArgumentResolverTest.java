package com.hqpush.biz.config;

import com.hqpush.biz.application.AuthService;
import com.hqpush.biz.application.TokenService;
import com.hqpush.biz.interfaces.AuthController;
import org.junit.jupiter.api.Test;
import org.springframework.core.MethodParameter;
import org.springframework.dao.DataAccessResourceFailureException;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.web.context.request.ServletWebRequest;

import java.lang.reflect.Method;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

class CurrentUserIdArgumentResolverTest {

    @SuppressWarnings("unused")
    static class Handler {
        void withUser(@CurrentUserId String userId) {
        }

        void withoutAnnotation(String userId) {
        }

        void wrongType(@CurrentUserId Integer userId) {
        }
    }

    private MethodParameter param(String method, Class<?> type) throws Exception {
        Method m = Handler.class.getDeclaredMethod(method, type);
        return new MethodParameter(m, 0);
    }

    @Test
    void supportsOnlyAnnotatedStringParameter() throws Exception {
        TokenService tokens = mock(TokenService.class);
        CurrentUserIdArgumentResolver resolver = new CurrentUserIdArgumentResolver(tokens);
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

        Object uid = resolver.resolveArgument(param("withUser", String.class), null,
                new ServletWebRequest(req), null);
        assertEquals("uid-1", uid);
        verify(tokens).verify("access-token", "access");
    }

    @Test
    void rejectsMissingOrMalformedAuthorization() throws Exception {
        TokenService tokens = mock(TokenService.class);
        CurrentUserIdArgumentResolver resolver = new CurrentUserIdArgumentResolver(tokens);

        MockHttpServletRequest missing = new MockHttpServletRequest();
        assertThrows(AuthService.UnauthorizedException.class,
                () -> resolver.resolveArgument(param("withUser", String.class), null,
                        new ServletWebRequest(missing), null));

        MockHttpServletRequest basic = new MockHttpServletRequest();
        basic.addHeader("Authorization", "Basic abc");
        assertThrows(AuthService.UnauthorizedException.class,
                () -> resolver.resolveArgument(param("withUser", String.class), null,
                        new ServletWebRequest(basic), null));

        MockHttpServletRequest blank = new MockHttpServletRequest();
        blank.addHeader("Authorization", "Bearer ");
        assertThrows(AuthService.UnauthorizedException.class,
                () -> resolver.resolveArgument(param("withUser", String.class), null,
                        new ServletWebRequest(blank), null));
        verifyNoInteractions(tokens);
    }

    @Test
    void invalidTokenBecomesUnauthorized() throws Exception {
        TokenService tokens = mock(TokenService.class);
        when(tokens.verify("bad", "access")).thenThrow(new IllegalArgumentException("bad token"));
        CurrentUserIdArgumentResolver resolver = new CurrentUserIdArgumentResolver(tokens);
        MockHttpServletRequest req = new MockHttpServletRequest();
        req.addHeader("Authorization", "Bearer bad");
        assertThrows(AuthService.UnauthorizedException.class,
                () -> resolver.resolveArgument(param("withUser", String.class), null,
                        new ServletWebRequest(req), null));
    }

    @Test
    void redisFailureBecomesDependencyUnavailable() throws Exception {
        TokenService tokens = mock(TokenService.class);
        when(tokens.verify("access-token", "access"))
                .thenThrow(new DataAccessResourceFailureException("redis down"));
        CurrentUserIdArgumentResolver resolver = new CurrentUserIdArgumentResolver(tokens);
        MockHttpServletRequest req = new MockHttpServletRequest();
        req.addHeader("Authorization", "Bearer access-token");
        assertThrows(AuthController.DependencyUnavailableException.class,
                () -> resolver.resolveArgument(param("withUser", String.class), null,
                        new ServletWebRequest(req), null));
    }
}
