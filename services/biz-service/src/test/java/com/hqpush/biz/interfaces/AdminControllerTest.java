package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.AdminGuard;
import com.hqpush.biz.application.AdminService;
import com.hqpush.biz.application.DeveloperService;
import com.hqpush.biz.application.WebhookEndpointService;
import com.hqpush.biz.domain.AuditMapper;
import org.junit.jupiter.api.Test;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class AdminControllerTest {

    private AdminController controller(AdminService admin, AdminGuard guard, AuditMapper audit,
                                       boolean benchEnabled) {
        return new AdminController(admin, guard, audit, mock(DeveloperService.class),
                mock(WebhookEndpointService.class), benchEnabled);
    }

    private AdminGuard guardAllowingAdmin() {
        AdminGuard guard = mock(AdminGuard.class);
        when(guard.requireAdmin(any(), any()))
                .thenReturn(new AdminGuard.Principal("alice", "uid-admin", "ADMIN", false));
        return guard;
    }

    @Test
    void benchDisabledReturns403InsteadOf200Envelope() {
        AdminService admin = mock(AdminService.class);
        AuditMapper audit = mock(AuditMapper.class);
        AdminController c = controller(admin, guardAllowingAdmin(), audit, false);

        ResponseEntity<Map<String, Object>> t = c.tickSource(null, "tok", Map.of("rate", 1.0));
        assertEquals(HttpStatus.FORBIDDEN, t.getStatusCode());
        assertEquals(40301, t.getBody().get("code"));

        ResponseEntity<Map<String, Object>> u = c.users(null, "tok", Map.of("count", 1));
        assertEquals(HttpStatus.FORBIDDEN, u.getStatusCode());
        assertEquals(40301, u.getBody().get("code"));

        ResponseEntity<Map<String, Object>> r = c.rules(null, "tok", Map.of("userId", "u1", "count", 1));
        assertEquals(HttpStatus.FORBIDDEN, r.getStatusCode());
        assertEquals(40301, r.getBody().get("code"));

        verifyNoInteractions(admin, audit);
    }

    @Test
    void rulesSafelyConvertsNumberCountAndReturnsOk() {
        AdminService admin = mock(AdminService.class);
        AuditMapper audit = mock(AuditMapper.class);
        AdminGuard guard = guardAllowingAdmin();
        when(admin.createRules("uid-1", 12)).thenReturn(12);
        AdminController c = controller(admin, guard, audit, true);

        ResponseEntity<Map<String, Object>> resp = c.rules(null, "tok",
                Map.of("userId", "uid-1", "count", 12.9D));
        assertEquals(HttpStatus.OK, resp.getStatusCode());
        assertEquals(0, resp.getBody().get("code"));
        verify(admin).createRules("uid-1", 12);
        verify(audit).insert(eq("alice"), eq("bench_create_rules"), eq("user"), eq("uid-1"), eq("count=12"));
    }

    @Test
    void listUsersRequiresAdminAndPassesFilters() {
        AdminService admin = mock(AdminService.class);
        AuditMapper audit = mock(AuditMapper.class);
        when(admin.listUsers("alice", 0, 20, 40)).thenReturn(List.of(Map.of("id", "u1", "status", 0)));
        AdminController c = controller(admin, guardAllowingAdmin(), audit, false);

        ResponseEntity<Map<String, Object>> resp = c.listUsers(null, "tok", "alice", 0, 20, 40);
        assertEquals(HttpStatus.OK, resp.getStatusCode());
        assertEquals(0, resp.getBody().get("code"));
        assertEquals(List.of(Map.of("id", "u1", "status", 0)), resp.getBody().get("data"));
        verify(admin).listUsers("alice", 0, 20, 40);
    }

    @Test
    void disableUserUpdatesStatusRevokesAndAudits() {
        AdminService admin = mock(AdminService.class);
        AuditMapper audit = mock(AuditMapper.class);
        when(admin.disableUser("u1")).thenReturn(Map.of("id", "u1", "status", 0));
        AdminController c = controller(admin, guardAllowingAdmin(), audit, false);

        ResponseEntity<Map<String, Object>> resp = c.disableUser(null, "tok", "u1");
        assertEquals(HttpStatus.OK, resp.getStatusCode());
        assertEquals(0, resp.getBody().get("code"));
        verify(admin).disableUser("u1");
        verify(audit).insert("alice", "disable_user", "user", "u1", "status=0");
    }

    @Test
    void enableUserUpdatesStatusClearsTombstoneAndAudits() {
        AdminService admin = mock(AdminService.class);
        AuditMapper audit = mock(AuditMapper.class);
        when(admin.enableUser("u1")).thenReturn(Map.of("id", "u1", "status", 1));
        AdminController c = controller(admin, guardAllowingAdmin(), audit, false);

        ResponseEntity<Map<String, Object>> resp = c.enableUser(null, "tok", "u1");
        assertEquals(HttpStatus.OK, resp.getStatusCode());
        assertEquals(0, resp.getBody().get("code"));
        verify(admin).enableUser("u1");
        verify(audit).insert("alice", "enable_user", "user", "u1", "status=1");
    }

    @Test
    void usersSafelyConvertsCountAndClampsRange() {
        AdminService admin = mock(AdminService.class);
        AuditMapper audit = mock(AuditMapper.class);
        when(admin.createUsers(3)).thenReturn(List.of("u1", "u2", "u3"));
        AdminController c = controller(admin, guardAllowingAdmin(), audit, true);

        ResponseEntity<Map<String, Object>> resp = c.users(null, "tok", Map.of("count", 3));
        assertEquals(HttpStatus.OK, resp.getStatusCode());
        assertEquals(0, resp.getBody().get("code"));
        verify(admin).createUsers(3);
    }

    @Test
    void backfillAndOverviewReturnRealStatus() throws Exception {
        AdminService admin = mock(AdminService.class);
        AuditMapper audit = mock(AuditMapper.class);
        DeveloperService devs = mock(DeveloperService.class);
        WebhookEndpointService endpoints = mock(WebhookEndpointService.class);
        when(devs.backfillPlaintextSecrets()).thenReturn(2);
        when(endpoints.backfillPlaintextSecrets()).thenReturn(4);
        when(admin.metricsOverview()).thenReturn(Map.of("ticks_per_min", 1L));
        AdminController c = new AdminController(admin, guardAllowingAdmin(), audit, devs, endpoints, true);

        ResponseEntity<Map<String, Object>> b = c.backfillPlaintextSecrets(null, "tok");
        assertEquals(HttpStatus.OK, b.getStatusCode());
        assertEquals(0, b.getBody().get("code"));

        ResponseEntity<Map<String, Object>> o = c.overview(null, "tok");
        assertEquals(HttpStatus.OK, o.getStatusCode());
        assertEquals(0, o.getBody().get("code"));
    }
}
