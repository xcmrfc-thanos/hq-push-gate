package config

import (
	"reflect"
	"testing"
)

func TestLoadProdRefusesWildcardDefaultAndExplicitWildcard(t *testing.T) {
	t.Setenv("HQ_PROFILE", "prod")
	t.Setenv("RUM_ALLOWED_ORIGINS", "")
	cfg := Load()
	if len(cfg.AllowedOrigins) != 0 {
		t.Fatalf("prod unset origins=%v, want empty (fail-closed)", cfg.AllowedOrigins)
	}

	t.Setenv("RUM_ALLOWED_ORIGINS", "*")
	cfg = Load()
	if len(cfg.AllowedOrigins) != 0 {
		t.Fatalf("prod wildcard origins=%v, want empty (fail-closed)", cfg.AllowedOrigins)
	}

	t.Setenv("RUM_ALLOWED_ORIGINS", "*,https://app.example.com,https://h5.example.com")
	cfg = Load()
	want := []string{"https://app.example.com", "https://h5.example.com"}
	if !reflect.DeepEqual(cfg.AllowedOrigins, want) {
		t.Fatalf("prod explicit origins=%v, want %v", cfg.AllowedOrigins, want)
	}
}

func TestLoadDevDefaultsToWildcard(t *testing.T) {
	t.Setenv("HQ_PROFILE", "")
	t.Setenv("RUM_ALLOWED_ORIGINS", "")
	cfg := Load()
	if !reflect.DeepEqual(cfg.AllowedOrigins, []string{"*"}) {
		t.Fatalf("dev default origins=%v, want [*]", cfg.AllowedOrigins)
	}
}
