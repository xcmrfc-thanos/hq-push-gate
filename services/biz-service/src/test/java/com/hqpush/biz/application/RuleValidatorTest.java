package com.hqpush.biz.application;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.application.exception.ForbiddenException;
import com.hqpush.biz.domain.AlertRule;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.infrastructure.persistence.AlertRuleMapper;
import com.hqpush.biz.infrastructure.persistence.UserVipMapper;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Date;
import java.util.Iterator;
import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/**
 * 规则校验器单测（拆分 2/3）：消费 proto/fixtures/conditions 契约夹具并验证 allow_sms 与端点水化。
 */
class RuleValidatorTest {

    private final ObjectMapper om = new ObjectMapper();
    private AlertRuleMapper ruleMapper;
    private UserVipMapper vipMapper;
    private WebhookEndpointService endpointService;
    private RuleValidator validator;

    @BeforeEach
    void setup() {
        ruleMapper = Mockito.mock(AlertRuleMapper.class);
        vipMapper = Mockito.mock(UserVipMapper.class);
        endpointService = Mockito.mock(WebhookEndpointService.class);
        validator = new RuleValidator(ruleMapper, vipMapper, endpointService, om);
    }

    @Test
    void validRuleFixturesProduceCanonicalJsonViaRuleCore() throws Exception {
        Path dir = Path.of("..", "..", "proto", "fixtures", "conditions");
        JsonNode cases = om.readTree(Files.readAllBytes(dir.resolve("valid_rule.json"))).path("cases");
        assertTrue(cases.size() > 0);
        for (JsonNode c : cases) {
            String out = validator.canonicalizeCondition(
                    c.path("ruleType").asText(), om.writeValueAsString(c.path("input")));
            assertTrue(jsonEquals(om.readTree(out), c.path("canonical")),
                    "canonical mismatch: " + c.path("name").asText() + " -> " + out);
        }
    }

    @Test
    void invalidRuleFixturesAreRejectedAsBadRequest() throws Exception {
        Path dir = Path.of("..", "..", "proto", "fixtures", "conditions");
        JsonNode cases = om.readTree(Files.readAllBytes(dir.resolve("invalid_rule.json"))).path("cases");
        assertTrue(cases.size() > 0);
        for (JsonNode c : cases) {
            assertThrows(BadRequestException.class, () -> validator.canonicalizeCondition(
                            c.path("ruleType").asText(), om.writeValueAsString(c.path("input"))),
                    "must reject: " + c.path("name").asText());
        }
    }

    @Test
    void checkChannelPermissionEnforcesAllowSmsAndExpiry() {
        UserVip expiredVip = new UserVip();
        expiredVip.setPlanType("vip2");
        expiredVip.setAllowSms(true);
        expiredVip.setExpireTime(new Date(System.currentTimeMillis() - 60_000));
        when(vipMapper.findByUserId("uid-expired")).thenReturn(expiredVip);

        assertThrows(ForbiddenException.class, () -> validator.checkChannelPermission("uid-expired", "sms"));
        assertDoesNotThrow(() -> validator.checkChannelPermission("uid-expired", "email"));

        UserVip activeVip = new UserVip();
        activeVip.setPlanType("vip1");
        activeVip.setAllowSms(true);
        activeVip.setExpireTime(new Date(System.currentTimeMillis() + 60_000));
        when(vipMapper.findByUserId("uid-vip")).thenReturn(activeVip);
        assertDoesNotThrow(() -> validator.checkChannelPermission("uid-vip", "sms"));
    }

    @Test
    void hydrateEndpointsParsesDbJsonToCanonicalList() {
        AlertRule r = new AlertRule();
        r.setEndpointIdsJson("[\"ep-1\",\"ep-2\"]");
        validator.hydrateEndpoints(r);
        assertEquals(List.of("ep-1", "ep-2"), r.getEndpointIds());

        AlertRule empty = new AlertRule();
        validator.hydrateEndpoints(empty);
        assertEquals(List.of(), empty.getEndpointIds());
    }

    private static boolean jsonEquals(JsonNode a, JsonNode b) {
        if (a.isNumber() && b.isNumber()) {
            return a.doubleValue() == b.doubleValue();
        }
        if (a.isObject() && b.isObject()) {
            if (a.size() != b.size()) {
                return false;
            }
            Iterator<String> it = a.fieldNames();
            while (it.hasNext()) {
                String f = it.next();
                if (!b.has(f) || !jsonEquals(a.get(f), b.get(f))) {
                    return false;
                }
            }
            return true;
        }
        if (a.isArray() && b.isArray()) {
            if (a.size() != b.size()) {
                return false;
            }
            for (int i = 0; i < a.size(); i++) {
                if (!jsonEquals(a.get(i), b.get(i))) {
                    return false;
                }
            }
            return true;
        }
        return a.equals(b);
    }
}
