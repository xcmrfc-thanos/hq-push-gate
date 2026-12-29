package infrastructure

import (
	"context"
	"testing"
	"time"
)

func TestNewClickHouseStoreReturnsErrorOnPingFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if store, err := NewClickHouseStore(ctx, "clickhouse://127.0.0.1:1/default?dial_timeout=100ms"); err == nil {
		_ = store.Close()
		t.Fatal("expected error when ClickHouse is unreachable")
	}
}
