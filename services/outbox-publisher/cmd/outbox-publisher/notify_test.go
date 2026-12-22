package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNotifyClientDeleteUserDataPathHeaderAndStatusHandling(t *testing.T) {
	var gotMethod, gotPath, gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.EscapedPath()
		gotToken = r.Header.Get("X-Internal-Token")
		if strings.Contains(r.URL.Path, "fail") {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := newNotifyClient(srv.URL+"/", "tok-1", nil)
	if err := c.DeleteUserData(context.Background(), "u/42"); err != nil {
		t.Fatalf("DeleteUserData: %v", err)
	}
	if gotMethod != http.MethodDelete || gotPath != "/internal/v1/user-data/u%2F42" {
		t.Fatalf("unexpected request method=%q path=%q", gotMethod, gotPath)
	}
	if gotToken != "tok-1" {
		t.Fatalf("X-Internal-Token=%q, want tok-1", gotToken)
	}
	if err := c.DeleteUserData(context.Background(), "fail-1"); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("expected status error containing 500, got %v", err)
	}
}

func TestNotifyClientRequiresBaseURLAndToken(t *testing.T) {
	for _, c := range []*notifyClient{
		nil,
		newNotifyClient("", "tok", nil),
		newNotifyClient("http://127.0.0.1:1", "", nil),
	} {
		if err := c.DeleteUserData(context.Background(), "u-1"); err == nil || !strings.Contains(err.Error(), "not configured") {
			t.Fatalf("expected not-configured error, got %v", err)
		}
	}
}
