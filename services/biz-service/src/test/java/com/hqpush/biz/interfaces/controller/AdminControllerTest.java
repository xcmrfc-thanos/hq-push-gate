package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.AdminService;
import com.hqpush.biz.infrastructure.persistence.AuditMapper;
import com.hqpush.biz.interfaces.dto.AdminDtos;
import org.junit.jupiter.api.Test;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;

import java.util.Date;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** AdminController 单测：bench 开关 403、用户分页契约与审计留痕。 */
class AdminControllerTest {

    private AdminGuard guardAllowingAdmin() {
        AdminGuard guard = mock(AdminGuard.class);
        when(guard.requireAdmin(any(), any()))
                .thenReturn(new AdminGuard.Principal("alice", "uid-admin", "ADMIN", false));
        return guard;
    }

    @Test
    void benchDisabledReturns403WithoutCallingAdminService() {
        AdminService admin = mock(AdminService.class);
        AuditMapper audit = mock(AuditMapper.class);
        AdminController c = new AdminController(admin, guardAllowingAdmin(), audit, false);

        assertEquals(HttpStatus.FORBIDDEN,
                c.tickSource(null, "tok", new AdminDtos.TickSourceRequest(1.0)).getStatusCode());
        assertEquals(HttpStatus.FORBIDDEN,
                c.users(null, "tok", new AdminDtos.BenchUsersRequest(1)).getStatusCode());
        assertEquals(HttpStatus.FORBIDDEN,
                c.rules(null, "tok", new AdminDtos.BenchRulesRequest("u1", 1)).getStatusCode());
        verifyNoInteractions(admin, audit);
    }

    @Test
    void listUsersReturnsStructuredPagedResponseAndAuditActionsWork() {
        AdminService admin = mock(AdminService.class);
        AuditMapper audit = mock(AuditMapper.class);
        AdminService.UserPage page = new AdminService.UserPage(
                List.of(new AdminService.AdminUserSummary("u1", "alice", "a***@ex.com", "138****8000", 1, new Date())),
                1L, 20, 0);
        when(admin.listUsers("alice", 1, 20, 0)).thenReturn(page);
        when(admin.disableUser("u1")).thenReturn(Map.of("id", "u1", "status", 0));
        when(admin.createRules("u1", 12)).thenReturn(12);

        AdminController c = new AdminController(admin, guardAllowingAdmin(), audit, true);
        ResponseEntity<Map<String, Object>> listResp = c.listUsers(null, "tok", "alice", 1, 20, 0);
        assertEquals(HttpStatus.OK, listResp.getStatusCode());
        assertEquals(page, listResp.getBody().get("data"));

        assertEquals(HttpStatus.OK, c.disableUser(null, "tok", "u1").getStatusCode());
        verify(audit).insert("alice", "disable_user", "user", "u1", "status=0");

        assertEquals(HttpStatus.OK, c.rules(null, "tok", new AdminDtos.BenchRulesRequest("u1", 12)).getStatusCode());
        verify(admin).createRules("u1", 12);
    }
}
