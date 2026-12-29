package infrastructure

import (
	"log/slog"
	"strings"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/config"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure/source"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure/source/eastmoney"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure/source/sim"
)

// NewSourceRegistry 创建内置行情源注册中心，默认注册 sim 与 eastmoney 策略。
func NewSourceRegistry() *source.Registry {
	reg := source.NewRegistry()
	reg.Register("sim", func(cfg config.Config, ingest source.Ingest, log *slog.Logger) source.MarketSource {
		return sim.NewTicker(ingest, log, cfg.SimSymbols, cfg.SimRate, cfg.SimBatch)
	})
	reg.Register("eastmoney", func(cfg config.Config, ingest source.Ingest, log *slog.Logger) source.MarketSource {
		return eastmoney.NewPoller(
			eastmoney.NewClient(), ingest, log,
			cfg.EastSymbols, cfg.EastInterval, cfg.EastMinGap, cfg.EastBackoff, cfg.EastBackoffMax,
			cfg.EastMaxBatch, cfg.EastSession,
		)
	})
	return reg
}

// BuildMarketSource 根据配置构建单源或主备 FailoverSource；若配置了多源（逗号分隔或 BackupSource），
// 自动包装 FailoverSource 并返回其实例以便挂载 /readyz 健康探针。
func BuildMarketSource(
	reg *source.Registry,
	cfg config.Config,
	ingest source.Ingest,
	metrics *obs.Metrics,
	log *slog.Logger,
) (domain.MarketSource, *FailoverSource) {
	names := parseSourceNames(cfg.Source, cfg.BackupSource)
	if len(names) == 0 {
		return nil, nil
	}
	if len(names) == 1 {
		src, ok := reg.Build(names[0], cfg, ingest, log)
		if !ok {
			return nil, nil
		}
		return src, nil
	}

	var failover *FailoverSource
	tracked := &observedIngest{
		next: ingest,
		onTick: func() {
			if failover != nil {
				failover.RecordTick()
			}
		},
	}
	built := make([]domain.MarketSource, 0, len(names))
	for _, name := range names {
		if src, ok := reg.Build(name, cfg, tracked, log); ok {
			built = append(built, src)
		}
	}
	if len(built) == 0 {
		return nil, nil
	}
	if len(built) == 1 {
		return built[0], nil
	}
	failover = NewFailoverSource(built, FailoverConfig{
		StaleTimeout:     cfg.SourceStaleTimeout,
		RecoveryInterval: cfg.SourceRecoveryInterval,
		Metrics:          metrics,
		Log:              log,
	})
	return failover, failover
}

func parseSourceNames(primary, backup string) []string {
	var raw []string
	for _, part := range strings.Split(primary, ",") {
		raw = append(raw, part)
	}
	for _, part := range strings.Split(backup, ",") {
		raw = append(raw, part)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		name := strings.ToLower(strings.TrimSpace(item))
		if name == "" || name == "off" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}
