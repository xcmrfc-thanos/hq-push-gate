// Package sim 提供内置模拟行情源，通过几何随机游走生成 A 股 tick，
// 用于本地联调与全链路压测，并支持经 /internal/bench/tick-source 运行时调压。
package sim

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"sync/atomic"
	"time"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure/source"
)

const shutdownFlushTimeout = 2 * time.Second

// Ticker 实现 source.MarketSource 与运行时速率调节接口的模拟行情源。
type Ticker struct {
	ingest source.Ingest
	log    *slog.Logger
	count  int          // 模拟标的数量（600000 起）
	rate   atomic.Int64 // 每秒 tick 批次数（float64 位模式；可运行时调压）
	batch  int          // 每批 tick 数
}

// NewTicker 创建内置模拟行情源。
func NewTicker(ingest source.Ingest, log *slog.Logger, count int, rate float64, batch int) *Ticker {
	t := &Ticker{ingest: ingest, log: log, count: count, batch: batch}
	t.UpdateRate(rate)
	return t
}

// Name 返回行情源策略名称 "sim"。
func (t *Ticker) Name() string { return "sim" }

// UpdateRate 在运行时动态调整每秒发射批次数（由 /internal/bench/tick-source 调用）。
func (t *Ticker) UpdateRate(rate float64) { t.rate.Store(int64(math.Float64bits(rate))) }

// Rate 返回当前生效的每秒发射批次数。
func (t *Ticker) Rate() float64 { return math.Float64frombits(uint64(t.rate.Load())) }

type symState struct {
	symbol string
	price  float64
	pre    float64
	vol    float64
}

// Run 以 100ms 步进节拍按目标速率累积发射模拟 tick；ctx 取消时以有界停机上下文冲刷残留批次后退出。
func (t *Ticker) Run(ctx context.Context) error {
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	var syms []*symState
	if t.count > 0 {
		syms = make([]*symState, t.count)
		for i := range syms {
			pre := 10 + rng.Float64()*90
			syms[i] = &symState{
				symbol: fmt.Sprintf("%06d", 600000+i),
				price:  pre,
				pre:    pre,
				vol:    rng.Float64() * 1e5,
			}
		}
	}

	const step = 100 * time.Millisecond
	tk := time.NewTicker(step)
	defer tk.Stop()

	batchCap := t.batch
	if batchCap < 0 {
		batchCap = 0
	}
	batch := make([]*domain.Tick, 0, batchCap)
	flush := func(fctx context.Context) error {
		if len(batch) == 0 {
			return nil
		}
		if _, err := t.ingest.Ingest(fctx, batch); err != nil {
			return err
		}
		batch = batch[:0]
		return nil
	}

	var rateAcc float64
	for {
		select {
		case <-ctx.Done():
			if len(batch) == 0 {
				return nil
			}
			shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownFlushTimeout)
			defer cancel()
			return flush(shutCtx)
		case <-tk.C:
		}
		rate := t.Rate()
		if rate <= 0 {
			rateAcc = 0
			continue
		}
		if len(syms) == 0 {
			continue
		}
		rateAcc += rate * step.Seconds()
		emit := int(rateAcc)
		if emit < 1 {
			continue
		}
		rateAcc -= float64(emit)

		stepCtx, tid := obs.EnsureTrace(ctx)
		now := time.Now().UnixMilli()
		for i := 0; i < emit*t.batch; i++ {
			s := syms[rng.Intn(len(syms))]
			s.price = s.price * (1 + (rng.Float64()-0.5)/100)
			s.vol += rng.Float64() * 100
			batch = append(batch, &domain.Tick{
				Market:      domain.MarketAShare,
				Symbol:      s.symbol,
				TraceId:     tid,
				Exchange:    "SSE",
				TimestampMS: now,
				LastPrice:   round2(s.price),
				Open:        round2(s.pre),
				High:        round2(s.price * 1.005),
				Low:         round2(s.price * 0.995),
				PreClose:    round2(s.pre),
				Volume:      s.vol,
				Amount:      s.vol * s.price,
			})
			if len(batch) >= cap(batch) {
				if err := flush(stepCtx); err != nil {
					return err
				}
			}
		}
		if err := flush(stepCtx); err != nil {
			return err
		}
	}
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }
