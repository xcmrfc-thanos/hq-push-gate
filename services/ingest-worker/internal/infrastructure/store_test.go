package infrastructure

import (
	"context"
	"testing"
	"time"

	"github.com/hqpush/gate/services/ingest-worker/internal/domain"
)

func TestBuildAlertEventInsertFormatsTriggerAtUTC(t *testing.T) {
	origLocal := time.Local
	time.Local = time.FixedZone("UTC+8", 8*3600)
	defer func() { time.Local = origLocal }()

	rows := []domain.AlertEventRow{{EventID: "e1", TriggerTS: 1700000000123}}
	_, args := buildAlertEventInsert(rows)
	want := time.UnixMilli(1700000000123).UTC().Format(time.DateTime)
	if got := args[6].(string); got != want {
		t.Fatalf("trigger_at = %q, want UTC %q", got, want)
	}
}

func TestNewDorisStoreReturnsErrorOnPingFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if store, err := NewDorisStore(ctx, "hqpush:hqpush@tcp(127.0.0.1:1)/doris?timeout=100ms"); err == nil {
		_ = store.Close()
		t.Fatal("expected error when Doris is unreachable")
	}
}

func TestNewClickHouseStoreReturnsErrorOnPingFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if store, err := NewClickHouseStore(ctx, "clickhouse://127.0.0.1:1/default?dial_timeout=100ms"); err == nil {
		_ = store.Close()
		t.Fatal("expected error when ClickHouse is unreachable")
	}
}
