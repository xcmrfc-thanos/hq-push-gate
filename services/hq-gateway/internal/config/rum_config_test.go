package config

import (
	"reflect"
	"testing"
)

func TestLoadRumProdRefusesWildcardDefaultAndExplicitWildcard(t *testing.T) {
	t.Setenv("HQ_PROFILE", "prod")
	t.Setenv("RUM_ALLOWED_ORIGINS", "")
	cfg := LoadRum()
	if len(cfg.AllowedOrigins) != 0 {
		t.Fatalf("prod unset origins=%v, want empty (fail-closed)", cfg.AllowedOrigins)
	}

	t.Setenv("RUM_ALLOWED_ORIGINS", "*")
	cfg = LoadRum()
	if len(cfg.AllowedOrigins) != 0 {
		t.Fatalf("prod wildcard origins=%v, want empty (fail-closed)", cfg.AllowedOrigins)
	}

	t.Setenv("RUM_ALLOWED_ORIGINS", "*,https://app.example.com,https://h5.example.com")
	cfg = LoadRum()
	want := []string{"https://app.example.com", "https://h5.example.com"}
	if !reflect.DeepEqual(cfg.AllowedOrigins, want) {
		t.Fatalf("prod explicit origins=%v, want %v", cfg.AllowedOrigins, want)
	}
}

func TestLoadRumDevDefaultsToWildcard(t *testing.T) {
	t.Setenv("HQ_PROFILE", "")
	t.Setenv("RUM_ALLOWED_ORIGINS", "")
	cfg := LoadRum()
	if !reflect.DeepEqual(cfg.AllowedOrigins, []string{"*"}) {
		t.Fatalf("dev default origins=%v, want [*]", cfg.AllowedOrigins)
	}
}
