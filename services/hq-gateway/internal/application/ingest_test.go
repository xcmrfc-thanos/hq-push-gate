package application

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

type batchPub struct {
	batchCalls int
	single     int
	batchN     int
	fail       error
}

func (p *batchPub) PublishTick(context.Context, *domain.Tick) error {
	p.single++
	return p.fail
}
func (p *batchPub) PublishTicks(_ context.Context, ts []*domain.Tick) error {
	p.batchCalls++
	p.batchN += len(ts)
	return p.fail
}

func TestIngestUsesBatchPublisherAfterValidation(t *testing.T) {
	pub := &batchPub{}
	svc := NewIngestService(pub, slog.Default(), obs.NewMetrics())
	ticks := []*domain.Tick{
		{Market: domain.MarketAShare, Symbol: "600000", LastPrice: 10, TimestampMS: 1},
		{Market: domain.MarketAShare, Symbol: " bad ", LastPrice: 0, TimestampMS: 1}, // rejected
		{Market: domain.MarketAShare, Symbol: "000001", LastPrice: 11, TimestampMS: 1},
	}
	rejected, err := svc.Ingest(context.Background(), ticks)
	if err != nil {
		t.Fatal(err)
	}
	if rejected != 1 {
		t.Fatalf("want 1 rejected, got %d", rejected)
	}
	if pub.batchCalls != 1 || pub.batchN != 2 || pub.single != 0 {
		t.Fatalf("want one batch of 2, got calls=%d n=%d single=%d", pub.batchCalls, pub.batchN, pub.single)
	}
}

func TestIngestBatchFailureReturnsError(t *testing.T) {
	pub := &batchPub{fail: errors.New("kafka down")}
	svc := NewIngestService(pub, slog.Default(), obs.NewMetrics())
	_, err := svc.Ingest(context.Background(), []*domain.Tick{
		{Market: domain.MarketAShare, Symbol: "600000", LastPrice: 10, TimestampMS: 1},
	})
	if err == nil {
		t.Fatal("expect batch failure")
	}
}

func TestIngestNilTickRejectedWithoutPanic(t *testing.T) {
	pub := &batchPub{}
	svc := NewIngestService(pub, slog.Default(), obs.NewMetrics())
	ticks := []*domain.Tick{
		nil,
		{Market: domain.MarketAShare, Symbol: "600000", LastPrice: 10, TimestampMS: 1},
	}
	rejected, err := svc.Ingest(context.Background(), ticks)
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if rejected != 1 {
		t.Fatalf("want 1 rejected, got %d", rejected)
	}
	if pub.batchCalls != 1 || pub.batchN != 1 {
		t.Fatalf("want one batch of 1, got calls=%d n=%d", pub.batchCalls, pub.batchN)
	}
}
