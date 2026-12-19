package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

type fakeUserDataStore struct {
	uid string
}

func (f *fakeUserDataStore) ExportUserData(_ context.Context, uid string) (map[string]any, error) {
	f.uid = uid
	return map[string]any{"user_id": uid, "notify_send_logs": []any{}}, nil
}
func (f *fakeUserDataStore) DeleteUserData(_ context.Context, uid string) (map[string]int64, error) {
	f.uid = uid
	return map[string]int64{"notify_send_log": 2, "alert_record": 3}, nil
}

func TestUserDataEndpointsAuthAndOps(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &fakeUserDataStore{}
	r := gin.New()
	RegisterUserData(r, store, "tok")
	uid := "01900000-0000-7000-8000-000000000001"

	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/internal/v1/users/" + uid + "/export"},
		{http.MethodDelete, "/internal/v1/users/" + uid + "/data"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without token status=%d, want 401", tc.method, tc.path, w.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/internal/v1/users/"+uid+"/export", nil)
	req.Header.Set("X-Internal-Token", "tok")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || store.uid != uid {
		t.Fatalf("export status=%d uid=%q body=%s", w.Code, store.uid, w.Body.String())
	}
	req = httptest.NewRequest(http.MethodDelete, "/internal/v1/users/"+uid+"/data", nil)
	req.Header.Set("X-Internal-Token", "tok")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || store.uid != uid {
		t.Fatalf("delete status=%d uid=%q body=%s", w.Code, store.uid, w.Body.String())
	}
}
