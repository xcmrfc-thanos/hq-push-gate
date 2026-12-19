package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.PrivacyService;
import org.junit.jupiter.api.Test;
import org.mockito.Mockito;

import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

class MeControllerTest {

    @Test
    void exportUsesAuthenticatedUid() {
        PrivacyService privacy = mock(PrivacyService.class);
        AuthController auth = mock(AuthController.class);
        MeController c = new MeController(privacy, auth);
        when(auth.currentUid("Bearer t")).thenReturn("uid-1");
        when(privacy.exportUserData("uid-1")).thenReturn(Map.of("user", Map.of("id", "uid-1")));
        Map<String, Object> resp = c.export("Bearer t");
        assertEquals(0, resp.get("code"));
        verify(privacy).exportUserData("uid-1");
    }

    @Test
    @SuppressWarnings("unchecked")
    void deleteAccountUsesAuthenticatedUid() {
        PrivacyService privacy = mock(PrivacyService.class);
        AuthController auth = mock(AuthController.class);
        MeController c = new MeController(privacy, auth);
        when(auth.currentUid("Bearer t")).thenReturn("uid-1");
        when(privacy.deleteAccount("uid-1")).thenReturn(Map.of("user", 1));
        Map<String, Object> resp = c.deleteAccount("Bearer t");
        assertEquals(0, resp.get("code"));
        Map<String, Object> data = (Map<String, Object>) resp.get("data");
        assertEquals(true, data.get("deleted"));
        verify(privacy).deleteAccount("uid-1");
    }
}
