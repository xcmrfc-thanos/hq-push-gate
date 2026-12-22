package config

import (
	"testing"
	"time"
)

func TestLoadHardeningDefaults(t *testing.T) {
	t.Setenv("WS_GATEWAY_MAX_CONNS", "")
	t.Setenv("WS_GATEWAY_PING_INTERVAL", "")
	t.Setenv("WS_GATEWAY_READ_TIMEOUT", "")
	t.Setenv("WS_GATEWAY_DRAIN_GRACE", "")
	t.Setenv("WS_GATEWAY_MAX_CONNS_PER_USER", "")
	cfg := Load()
	if cfg.MaxConns != 200000 {
		t.Fatalf("MaxConns=%d, want 200000", cfg.MaxConns)
	}
	if cfg.MaxConnsPerUser != 10 {
		t.Fatalf("MaxConnsPerUser=%d, want 10", cfg.MaxConnsPerUser)
	}
	if cfg.PingInterval != 30*time.Second {
		t.Fatalf("PingInterval=%v, want 30s", cfg.PingInterval)
	}
	if cfg.ReadTimeout != 90*time.Second {
		t.Fatalf("ReadTimeout=%v, want 90s", cfg.ReadTimeout)
	}
}

func TestLoadHardeningOverrides(t *testing.T) {
	t.Setenv("WS_GATEWAY_MAX_CONNS", "1234")
	t.Setenv("WS_GATEWAY_PING_INTERVAL", "15s")
	t.Setenv("WS_GATEWAY_READ_TIMEOUT", "45s")
	t.Setenv("WS_GATEWAY_DRAIN_GRACE", "20s")
	t.Setenv("WS_GATEWAY_MAX_CONNS_PER_USER", "3")
	cfg := Load()
	if cfg.MaxConns != 1234 {
		t.Fatalf("MaxConns=%d, want 1234", cfg.MaxConns)
	}
	if cfg.MaxConnsPerUser != 3 {
		t.Fatalf("MaxConnsPerUser=%d, want 3", cfg.MaxConnsPerUser)
	}
	if cfg.PingInterval != 15*time.Second || cfg.ReadTimeout != 45*time.Second || cfg.DrainGrace != 20*time.Second {
		t.Fatalf("unexpected durations: ping=%v read=%v drain=%v", cfg.PingInterval, cfg.ReadTimeout, cfg.DrainGrace)
	}
}

func TestLoadEntitlementFallbackEnv(t *testing.T) {
	t.Setenv("BIZ_ENTITLEMENT_URL", "")
	t.Setenv("HQ_INTERNAL_TOKEN", "")
	cfg := Load()
	if cfg.BizEntitlementURL != "" || cfg.HQInternalToken != "" {
		t.Fatalf("entitlement fallback should default disabled: url=%q token=%q", cfg.BizEntitlementURL, cfg.HQInternalToken)
	}

	t.Setenv("BIZ_ENTITLEMENT_URL", " http://biz-service:8080/ ")
	t.Setenv("HQ_INTERNAL_TOKEN", " secret-tok ")
	cfg = Load()
	if cfg.BizEntitlementURL != "http://biz-service:8080/" {
		t.Fatalf("BizEntitlementURL=%q, want trimmed URL", cfg.BizEntitlementURL)
	}
	if cfg.HQInternalToken != "secret-tok" {
		t.Fatalf("HQInternalToken=%q, want trimmed token", cfg.HQInternalToken)
	}
}
