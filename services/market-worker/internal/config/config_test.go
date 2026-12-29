package config

import (
	"testing"
	"time"
)

func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"MARKET_WORKER_HTTP_ADDR",
		"MARKET_WORKER_ENABLE_PUSH",
		"MARKET_WORKER_ENABLE_INGEST",
		"MARKET_WORKER_ENABLE_ALERT_ARCHIVE",
		"MARKET_WORKER_GROUP_ID",
		"MARKET_WORKER_MERGE_WINDOW_MS",
		"MARKET_WORKER_COMMIT_INTERVAL_MS",
		"MARKET_WORKER_BATCH_SIZE",
		"MARKET_WORKER_FLUSH_INTERVAL_MS",
		"MARKET_WORKER_COMPUTE_MODE",
		"MARKET_WORKER_PG_DSN",
		"MARKET_WORKER_ENGINE_GROUP_ID",
		"MARKET_WORKER_KLINE_GRACE_MS",
	} {
		t.Setenv(k, "")
	}
}

func TestLoadDefaults(t *testing.T) {
	clearConfigEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.HTTPAddr != ":23022" {
		t.Fatalf("HTTPAddr=%q want :23022", cfg.HTTPAddr)
	}
	if !cfg.EnablePush || !cfg.EnableIngest || cfg.EnableAlertArchive {
		t.Fatalf("flags push=%v ingest=%v archive=%v want true/true/false",
			cfg.EnablePush, cfg.EnableIngest, cfg.EnableAlertArchive)
	}
	if cfg.GroupID != "market-worker" {
		t.Fatalf("GroupID=%q want market-worker", cfg.GroupID)
	}
	if cfg.MergeWindow != 200*time.Millisecond || cfg.CommitInterval != time.Second || cfg.FlushInterval != time.Second {
		t.Fatalf("durations merge=%v commit=%v flush=%v", cfg.MergeWindow, cfg.CommitInterval, cfg.FlushInterval)
	}
	if cfg.BatchSize != 5000 {
		t.Fatalf("BatchSize=%d want 5000", cfg.BatchSize)
	}
	if cfg.ComputeMode != ComputeModeFlink {
		t.Fatalf("ComputeMode=%q want %q", cfg.ComputeMode, ComputeModeFlink)
	}
	if cfg.PGDSN != "" {
		t.Fatalf("PGDSN=%q want empty", cfg.PGDSN)
	}
	if cfg.EngineGroupID != "market-worker-engine" {
		t.Fatalf("EngineGroupID=%q want market-worker-engine", cfg.EngineGroupID)
	}
	if cfg.KlineGraceMS != 2000 {
		t.Fatalf("KlineGraceMS=%d want 2000", cfg.KlineGraceMS)
	}
}

func TestLoadComputeModeAndEngineOptions(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("MARKET_WORKER_COMPUTE_MODE", " GO ")
	t.Setenv("MARKET_WORKER_PG_DSN", "postgres://u:p@127.0.0.1:5432/hq?sslmode=disable")
	t.Setenv("MARKET_WORKER_ENGINE_GROUP_ID", "custom-engine")
	t.Setenv("MARKET_WORKER_KLINE_GRACE_MS", "3500")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.ComputeMode != ComputeModeGo {
		t.Fatalf("ComputeMode=%q want %q", cfg.ComputeMode, ComputeModeGo)
	}
	if cfg.PGDSN != "postgres://u:p@127.0.0.1:5432/hq?sslmode=disable" {
		t.Fatalf("PGDSN=%q unexpected", cfg.PGDSN)
	}
	if cfg.EngineGroupID != "custom-engine" {
		t.Fatalf("EngineGroupID=%q want custom-engine", cfg.EngineGroupID)
	}
	if cfg.KlineGraceMS != 3500 {
		t.Fatalf("KlineGraceMS=%d want 3500", cfg.KlineGraceMS)
	}
}

func TestLoadRejectsInvalidComputeModeAndGrace(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("MARKET_WORKER_COMPUTE_MODE", "spark")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for invalid MARKET_WORKER_COMPUTE_MODE")
	}

	clearConfigEnv(t)
	t.Setenv("MARKET_WORKER_COMPUTE_MODE", "go")
	t.Setenv("MARKET_WORKER_KLINE_GRACE_MS", "-1")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for negative MARKET_WORKER_KLINE_GRACE_MS")
	}
}
