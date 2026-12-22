package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.domain.UserMapper;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.springframework.web.client.RestClient;

import javax.sql.DataSource;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.eq;
import static org.mockito.Mockito.*;

/** 管理端用户治理：分页列表参数归一、禁用/启用状态切换与会话吊销/解禁墓碑。 */
class AdminServiceTest {

    private UserMapper users;
    private TokenService tokens;
    private AdminService admin;

    @BeforeEach
    void setup() {
        users = mock(UserMapper.class);
        tokens = mock(TokenService.class);
        admin = new AdminService(mock(RestClient.class),
                new InternalTokenService("internal-secret", "", "dev"),
                mock(DataSource.class), mock(RestClient.class), new ObjectMapper(), users, tokens);
    }

    @Test
    void listUsersTrimsKeywordAndClampsPagination() {
        List<Map<String, Object>> rows = List.of(Map.of("id", "u1", "username", "alice"));
        when(users.listUsers("alice", 0, 20, 40)).thenReturn(rows);

        assertEquals(rows, admin.listUsers("  alice  ", 0, 20, 40));
        verify(users).listUsers("alice", 0, 20, 40);
    }

    @Test
    void listUsersBlankKeywordBecomesNullAndBoundsLimitOffset() {
        when(users.listUsers(null, null, 200, 0)).thenReturn(List.of());

        assertTrue(admin.listUsers("   ", null, 999, -5).isEmpty());
        verify(users).listUsers(isNull(), isNull(), eq(200), eq(0));
    }

    @Test
    void disableUserSetsStatusZeroAndWritesDisabledTombstone() {
        when(users.updateStatus("u1", 0)).thenReturn(1);

        Map<String, Object> out = admin.disableUser("u1");
        assertEquals("u1", out.get("id"));
        assertEquals(0, out.get("status"));
        verify(users).updateStatus("u1", 0);
        verify(tokens).revokeAllForDisabled("u1");
        verify(tokens, never()).clearDisabled(any());
    }

    @Test
    void disableUnknownUserThrowsNotFoundWithoutTouchingTokens() {
        when(users.updateStatus("missing", 0)).thenReturn(0);

        assertThrows(RuleService.NotFoundException.class, () -> admin.disableUser("missing"));
        verify(tokens, never()).revokeAllForDisabled(any());
    }

    @Test
    void enableUserSetsStatusOneAndClearsDisabledTombstone() {
        when(users.updateStatus("u1", 1)).thenReturn(1);

        Map<String, Object> out = admin.enableUser("u1");
        assertEquals(1, out.get("status"));
        verify(users).updateStatus("u1", 1);
        verify(tokens).clearDisabled("u1");
        verify(tokens, never()).revokeAllForDisabled(any());
    }

    @Test
    void enableUnknownUserThrowsNotFoundWithoutClearingTokens() {
        when(users.updateStatus("missing", 1)).thenReturn(0);

        assertThrows(RuleService.NotFoundException.class, () -> admin.enableUser("missing"));
        verify(tokens, never()).clearDisabled(any());
    }
}
