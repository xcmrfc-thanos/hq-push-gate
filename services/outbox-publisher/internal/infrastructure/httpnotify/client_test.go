package httpnotify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hqpush/gate/packages/obs"
)

func TestClientDeleteUserDataPathHeaderTraceparentAndStatus(t *testing.T) {
	var gotMethod, gotPath, gotToken, gotTraceparent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.EscapedPath()
		gotToken = r.Header.Get("X-Internal-Token")
		gotTraceparent = r.Header.Get(obs.TraceparentHeader)
		if strings.Contains(r.URL.Path, "fail") {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewClient(srv.URL+"/", "tok-1", nil)
	ctx := obs.WithTrace(context.Background(), "deadbeef01234567deadbeef01234567")
	if err := c.DeleteUserData(ctx, "u/42"); err != nil {
		t.Fatalf("DeleteUserData: %v", err)
	}
	if gotMethod != http.MethodDelete || gotPath != "/internal/v1/users/u%2F42/data" {
		t.Fatalf("unexpected request method=%q path=%q", gotMethod, gotPath)
	}
	if gotToken != "tok-1" {
		t.Fatalf("X-Internal-Token=%q, want tok-1", gotToken)
	}
	if gotID := obs.TraceIDFromTraceparent(gotTraceparent); gotID != "deadbeef01234567deadbeef01234567" {
		t.Fatalf("traceparent=%q (parsed %q), want propagated W3C trace id", gotTraceparent, gotID)
	}
	if err := c.DeleteUserData(context.Background(), "fail-1"); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("expected status error containing 500, got %v", err)
	}
}

func TestClientRequiresBaseURLAndToken(t *testing.T) {
	for _, c := range []*Client{
		nil,
		NewClient("", "tok", nil),
		NewClient("http://127.0.0.1:1", "", nil),
	} {
		if err := c.DeleteUserData(context.Background(), "u-1"); err == nil || !strings.Contains(err.Error(), "not configured") {
			t.Fatalf("expected not-configured error, got %v", err)
		}
	}
}
