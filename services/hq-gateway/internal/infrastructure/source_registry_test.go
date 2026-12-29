package infrastructure

import (
	"context"
	"log/slog"
	"reflect"
	"testing"

	"github.com/hqpush/gate/services/hq-gateway/internal/config"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure/source/sim"
)

type noopIngest struct{}

func (noopIngest) Ingest(context.Context, []*domain.Tick) (int, error) { return 0, nil }

func TestNewSourceRegistryBuildsKnownStrategies(t *testing.T) {
	reg := NewSourceRegistry()
	wantNames := []string{"eastmoney", "sim"}
	if got := reg.Names(); !reflect.DeepEqual(got, wantNames) {
		t.Fatalf("Names()=%v want %v", got, wantNames)
	}

	cfg := config.Load()
	src, ok := reg.Build(" SIM ", cfg, noopIngest{}, slog.Default())
	if !ok || src == nil || src.Name() != "sim" {
		t.Fatalf("Build(sim)=(%v, %v), want sim source", src, ok)
	}
	if _, isSim := src.(*sim.Ticker); !isSim {
		t.Fatalf("expected *sim.Ticker, got %T", src)
	}

	em, ok := reg.Build("eastmoney", cfg, noopIngest{}, slog.Default())
	if !ok || em == nil || em.Name() != "eastmoney" {
		t.Fatalf("Build(eastmoney)=(%v, %v), want eastmoney source", em, ok)
	}

	for _, name := range []string{"", "off", "unknown"} {
		if got, ok := reg.Build(name, cfg, noopIngest{}, slog.Default()); ok || got != nil {
			t.Fatalf("Build(%q)=(%v, %v), want (nil, false)", name, got, ok)
		}
	}
}
