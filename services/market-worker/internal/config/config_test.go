package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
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
	} {
		t.Setenv(k, "")
	}
	cfg := Load()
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
}
