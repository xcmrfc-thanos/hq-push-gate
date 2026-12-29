package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.User;
import com.hqpush.biz.infrastructure.outbox.OutboxWriter;
import com.hqpush.biz.infrastructure.persistence.AlertRuleMapper;
import com.hqpush.biz.infrastructure.persistence.UserMapper;
import com.hqpush.biz.infrastructure.security.InternalTokenService;
import com.hqpush.rulecore.parser.ConditionParser;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;
import org.springframework.web.client.RestClient;

import javax.sql.DataSource;
import java.util.Date;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

/** AdminService 单测：LIKE 通配符转义、PII 脱敏、分页总数与 createRules 合法条件 + OutboxWriter。 */
class AdminServiceTest {

    private UserMapper users;
    private TokenService tokens;
    private AlertRuleMapper alertRules;
    private OutboxWriter outboxWriter;
    private AdminService admin;

    @BeforeEach
    void setup() {
        users = mock(UserMapper.class);
        tokens = mock(TokenService.class);
        alertRules = mock(AlertRuleMapper.class);
        outboxWriter = mock(OutboxWriter.class);
        admin = new AdminService(
                mock(RestClient.class),
                new InternalTokenService("internal-secret", "", "dev"),
                mock(DataSource.class),
                mock(RestClient.class),
                new ObjectMapper(),
                users,
                tokens,
                alertRules,
                outboxWriter);
    }

    @Test
    void listUsersEscapesLikeMasksPiiAndReturnsPagedTotal() {
        User u = new User();
        u.setId("u1");
        u.setUsername("alice_1");
        u.setEmail("alice@example.com");
        u.setPhone("13800138000");
        u.setStatus(1);
        u.setCreatedAt(new Date(1_700_000_000_000L));

        when(users.listUsers("%ali\\_ce\\%%", 1, 20, 40)).thenReturn(List.of(u));
        when(users.countUsers("%ali\\_ce\\%%", 1)).thenReturn(42L);

        AdminService.UserPage page = admin.listUsers("  ali_ce%  ", 1, 20, 40);
        assertEquals(42L, page.total());
        assertEquals(20, page.limit());
        assertEquals(40, page.offset());
        assertEquals(1, page.items().size());
        assertEquals("a***@example.com", page.items().get(0).email());
        assertEquals("138****8000", page.items().get(0).phone());
    }

    @Test
    void createRulesWritesValidV2ConditionAndOutboxEvents() {
        doAnswer(inv -> {
            inv.<AlertRule>getArgument(0).setId("rule-gen");
            return 1;
        }).when(alertRules).insert(any(AlertRule.class));

        int created = admin.createRules("uid-1", 3);
        assertEquals(3, created);

        ArgumentCaptor<AlertRule> cap = ArgumentCaptor.forClass(AlertRule.class);
        verify(alertRules, times(3)).insert(cap.capture());
        verify(outboxWriter, times(3)).writeRuleUpsert(any(AlertRule.class));
        for (AlertRule rule : cap.getAllValues()) {
            assertFalse(rule.getCondition().contains("\"type\""), rule.getCondition());
            assertDoesNotThrow(() -> ConditionParser.canonicalize(rule.getRuleType(), rule.getCondition()));
        }
    }

    @Test
    void disableAndEnableUserManageStatusAndTombstone() {
        when(users.updateStatus("u1", 0)).thenReturn(1);
        Map<String, Object> disabled = admin.disableUser("u1");
        assertEquals(0, disabled.get("status"));
        verify(tokens).revokeAllForDisabled("u1");

        when(users.updateStatus("u1", 1)).thenReturn(1);
        Map<String, Object> enabled = admin.enableUser("u1");
        assertEquals(1, enabled.get("status"));
        verify(tokens).clearDisabled("u1");

        when(users.updateStatus("missing", 0)).thenReturn(0);
        assertThrows(NotFoundException.class, () -> admin.disableUser("missing"));
    }
}
