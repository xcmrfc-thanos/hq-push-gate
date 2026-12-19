package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.CommerceService;
import com.hqpush.biz.domain.UserVip;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** 管理端发放：审计操作人取自已认证主体，忽略请求体中的 operator。 */
class CommerceControllerTest {

    @Test
    void grantUsesAuthenticatedPrincipalInsteadOfBodyOperator() {
        CommerceService commerce = mock(CommerceService.class);
        AdminGuard guard = mock(AdminGuard.class);
        AuthController auth = mock(AuthController.class);
        CommerceController c = new CommerceController(commerce, guard, auth);
        when(guard.requireAdmin("Bearer admin-token", null))
                .thenReturn(new AdminGuard.Principal("alice", "uid-admin", "ADMIN", false));
        UserVip vip = new UserVip();
        when(commerce.grant(eq("uid-user"), eq("vip1"), isNull(), eq("alice"))).thenReturn(vip);

        Map<String, Object> resp = c.grant("Bearer admin-token", null,
                Map.of("userId", "uid-user", "planType", "vip1", "operator", "spoofed-admin"));
        assertEquals(0, resp.get("code"));
        verify(commerce).grant("uid-user", "vip1", null, "alice");
        verify(commerce, never()).grant(any(), any(), any(), eq("spoofed-admin"));
    }

    @Test
    void grantViaInternalTokenAuditsInternalOperator() {
        CommerceService commerce = mock(CommerceService.class);
        AdminGuard guard = mock(AdminGuard.class);
        AuthController auth = mock(AuthController.class);
        CommerceController c = new CommerceController(commerce, guard, auth);
        when(guard.requireAdmin(null, "internal-secret"))
                .thenReturn(new AdminGuard.Principal(AdminGuard.INTERNAL_OPERATOR, null, "ADMIN", true));
        when(commerce.grant(eq("uid-user"), eq("vip2"), isNull(), eq(AdminGuard.INTERNAL_OPERATOR)))
                .thenReturn(new UserVip());
        Map<String, Object> resp = c.grant(null, "internal-secret",
                Map.of("userId", "uid-user", "planType", "vip2", "operator", "admin-ui"));
        assertEquals(0, resp.get("code"));
        verify(commerce).grant("uid-user", "vip2", null, AdminGuard.INTERNAL_OPERATOR);
    }
}
