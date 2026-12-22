package config

import "testing"

func TestLoadReadsSharedNotifyEndpointAndTokenForUserDataDelete(t *testing.T) {
	t.Setenv("HQ_NOTIFY_URL", " http://notify.ns-push.svc:23023 ")
	t.Setenv("HQ_INTERNAL_TOKEN", " shared-secret ")

	cfg := Load()
	if cfg.NotifyURL != "http://notify.ns-push.svc:23023" {
		t.Fatalf("NotifyURL=%q, want trimmed HQ_NOTIFY_URL", cfg.NotifyURL)
	}
	if cfg.InternalToken != "shared-secret" {
		t.Fatalf("InternalToken=%q, want trimmed HQ_INTERNAL_TOKEN", cfg.InternalToken)
	}
}

func TestLoadLeavesNotifyConfigEmptyWhenUnset(t *testing.T) {
	t.Setenv("HQ_NOTIFY_URL", "")
	t.Setenv("HQ_INTERNAL_TOKEN", "")

	cfg := Load()
	if cfg.NotifyURL != "" || cfg.InternalToken != "" {
		t.Fatalf("expected empty notify config, got url=%q token=%q", cfg.NotifyURL, cfg.InternalToken)
	}
}
