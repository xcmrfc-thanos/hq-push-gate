package engine

import (
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/services/market-worker/internal/domain"
)

const (
	// KlineWindowMs 为 1m K 线翻转窗口长度（60s）。
	KlineWindowMs int64 = 60_000
	// KlinePeriodMin 为实时聚合的 K 线周期（1 分钟）。
	KlinePeriodMin int32 = 1
)

type klineAcc struct {
	market    hqv1.Market
	symbol    string
	beginTsMs int64
	openTs    int64
	closeTs   int64
	open      float64
	high      float64
	low       float64
	close     float64
	minCumVol float64
	maxCumVol float64
	minCumAmt float64
	maxCumAmt float64
	traceID   string
}

type klineBaseline struct {
	lastTradingEpochDay int64
	lastCumTs           int64
	lastCumVol          float64
	lastCumAmt          float64
}

type klineSymbolState struct {
	mu        sync.Mutex
	windows   map[int64]*klineAcc
	baseline  *klineBaseline
	watermark int64
}

func newKlineSymbolState() *klineSymbolState {
	return &klineSymbolState{
		windows:   make(map[int64]*klineAcc),
		watermark: math.MinInt64,
	}
}

// KlineEngine 实现按 market:symbol 分片的 1m 事件时间 K 线聚合器（等价于 Flink KlineWindowFunction）。
// 支持乱序宽限（graceMs）、迟到数据丢弃、冷启动首笔基线（baselineOnFirstTick=true）及市场时区跨交易日重置。
type KlineEngine struct {
	mu                  sync.RWMutex
	symbols             map[string]*klineSymbolState
	graceMs             int64
	baselineOnFirstTick bool
	metrics             *Metrics
	log                 *slog.Logger
}

// NewKlineEngine 创建 1m K 线聚合引擎（默认 baselineOnFirstTick=true，graceMs<=0 时按 0 处理）。
func NewKlineEngine(graceMs int64, baselineOnFirstTick bool, metrics *Metrics, log *slog.Logger) *KlineEngine {
	if graceMs < 0 {
		graceMs = 0
	}
	return &KlineEngine{
		symbols:             make(map[string]*klineSymbolState),
		graceMs:             graceMs,
		baselineOnFirstTick: baselineOnFirstTick,
		metrics:             metrics,
		log:                 log,
	}
}

func (e *KlineEngine) getOrCreateSymbol(key string) *klineSymbolState {
	e.mu.RLock()
	s := e.symbols[key]
	e.mu.RUnlock()
	if s != nil {
		return s
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if s = e.symbols[key]; s != nil {
		return s
	}
	s = newKlineSymbolState()
	e.symbols[key] = s
	return s
}

// ProcessTick 归集单条行情 Tick 到对应 1m 桶，推进该标的水位线并在满足闭窗条件时按时间升序输出闭合 K 线。
func (e *KlineEngine) ProcessTick(tick *hqv1.Tick) []*hqv1.Kline {
	if tick == nil {
		return nil
	}
	key := domain.SymbolKey(tick.Market, tick.Symbol)
	s := e.getOrCreateSymbol(key)
	s.mu.Lock()
	defer s.mu.Unlock()

	ts := tick.TimestampMs
	windowStart := floorDiv(ts, KlineWindowMs) * KlineWindowMs
	windowEnd := windowStart + KlineWindowMs - 1

	if s.watermark > windowEnd {
		e.recordLateDropped()
		if e.log != nil {
			e.log.Debug("drop late kline tick",
				"symbol", tick.Symbol, "ts", ts, "window_start", windowStart, "watermark", s.watermark)
		}
		return nil
	}

	price := tick.LastPrice
	vol := tick.Volume
	amt := tick.Amount
	acc := s.windows[windowStart]
	if acc == nil {
		acc = &klineAcc{
			market:    tick.Market,
			symbol:    tick.Symbol,
			beginTsMs: windowStart,
			openTs:    ts,
			closeTs:   ts,
			open:      price,
			high:      price,
			low:       price,
			close:     price,
			minCumVol: vol,
			maxCumVol: vol,
			minCumAmt: amt,
			maxCumAmt: amt,
			traceID:   tick.TraceId,
		}
		s.windows[windowStart] = acc
	} else {
		if ts < acc.openTs {
			acc.openTs = ts
			acc.open = price
		}
		if ts >= acc.closeTs {
			acc.closeTs = ts
			acc.close = price
			acc.traceID = tick.TraceId
		}
		if price > acc.high {
			acc.high = price
		}
		if price < acc.low {
			acc.low = price
		}
		if vol < acc.minCumVol {
			acc.minCumVol = vol
		}
		if vol > acc.maxCumVol {
			acc.maxCumVol = vol
		}
		if amt < acc.minCumAmt {
			acc.minCumAmt = amt
		}
		if amt > acc.maxCumAmt {
			acc.maxCumAmt = amt
		}
	}

	if wm := ts - e.graceMs; wm > s.watermark {
		s.watermark = wm
	}
	return e.emitClosedLocked(s, s.watermark)
}

// FlushDue 根据当前毫秒时间 nowMs 刷出全部已超过 60s+graceMs 的空闲分钟桶，并推进对应标的水位线以拒绝后续迟到 Tick。
func (e *KlineEngine) FlushDue(nowMs int64) []*hqv1.Kline {
	cutoffWm := nowMs - e.graceMs
	e.mu.RLock()
	states := make([]*klineSymbolState, 0, len(e.symbols))
	for _, s := range e.symbols {
		states = append(states, s)
	}
	e.mu.RUnlock()

	var out []*hqv1.Kline
	for _, s := range states {
		s.mu.Lock()
		if len(s.windows) > 0 {
			emitted := e.emitClosedLocked(s, cutoffWm)
			if len(emitted) > 0 {
				if cutoffWm > s.watermark {
					s.watermark = cutoffWm
				}
				out = append(out, emitted...)
			}
		}
		s.mu.Unlock()
	}
	return out
}

// FlushAll 进程优雅退出时按事件时间升序冲刷全部残留活跃窗口。
func (e *KlineEngine) FlushAll() []*hqv1.Kline {
	e.mu.RLock()
	states := make([]*klineSymbolState, 0, len(e.symbols))
	for _, s := range e.symbols {
		states = append(states, s)
	}
	e.mu.RUnlock()

	var out []*hqv1.Kline
	for _, s := range states {
		s.mu.Lock()
		if len(s.windows) > 0 {
			out = append(out, e.emitClosedLocked(s, math.MaxInt64)...)
		}
		s.mu.Unlock()
	}
	return out
}

func (e *KlineEngine) emitClosedLocked(s *klineSymbolState, watermark int64) []*hqv1.Kline {
	var due []int64
	for winStart := range s.windows {
		winEnd := winStart + KlineWindowMs - 1
		if watermark > winEnd {
			due = append(due, winStart)
		}
	}
	if len(due) == 0 {
		return nil
	}
	slices.Sort(due)

	out := make([]*hqv1.Kline, 0, len(due))
	for _, winStart := range due {
		acc := s.windows[winStart]
		delete(s.windows, winStart)
		deltaV, deltaA := e.cumulativeDeltaLocked(s, acc)
		out = append(out, &hqv1.Kline{
			Market:    acc.market,
			Symbol:    acc.symbol,
			PeriodMin: KlinePeriodMin,
			BeginTsMs: winStart,
			Open:      acc.open,
			High:      acc.high,
			Low:       acc.low,
			Close:     acc.close,
			Volume:    deltaV,
			Amount:    deltaA,
			TraceId:   acc.traceID,
		})
		e.recordEmitted()
	}
	return out
}

func (e *KlineEngine) cumulativeDeltaLocked(s *klineSymbolState, acc *klineAcc) (float64, float64) {
	curEpochDay := tradingEpochDay(acc.market, acc.closeTs)
	base := s.baseline

	if base == nil {
		var deltaV, deltaA float64
		if e.baselineOnFirstTick {
			deltaV = max(0.0, acc.maxCumVol-acc.minCumVol)
			deltaA = max(0.0, acc.maxCumAmt-acc.minCumAmt)
		} else {
			deltaV = max(0.0, acc.maxCumVol)
			deltaA = max(0.0, acc.maxCumAmt)
		}
		s.baseline = &klineBaseline{
			lastTradingEpochDay: curEpochDay,
			lastCumTs:           acc.closeTs,
			lastCumVol:          acc.maxCumVol,
			lastCumAmt:          acc.maxCumAmt,
		}
		return deltaV, deltaA
	}

	if curEpochDay > base.lastTradingEpochDay {
		deltaV := max(0.0, acc.maxCumVol)
		deltaA := max(0.0, acc.maxCumAmt)
		base.lastTradingEpochDay = curEpochDay
		base.lastCumTs = acc.closeTs
		base.lastCumVol = acc.maxCumVol
		base.lastCumAmt = acc.maxCumAmt
		return deltaV, deltaA
	}

	if curEpochDay == base.lastTradingEpochDay &&
		acc.closeTs >= base.lastCumTs &&
		acc.maxCumVol >= base.lastCumVol {
		deltaV := acc.maxCumVol - base.lastCumVol
		deltaA := max(0.0, acc.maxCumAmt-base.lastCumAmt)
		base.lastCumTs = acc.closeTs
		base.lastCumVol = acc.maxCumVol
		base.lastCumAmt = acc.maxCumAmt
		return deltaV, deltaA
	}

	return 0.0, 0.0
}

func tradingEpochDay(m hqv1.Market, tsMs int64) int64 {
	var loc *time.Location
	switch m {
	case hqv1.Market_HK:
		loc = locHKT
	case hqv1.Market_US:
		loc = locNY
	case hqv1.Market_CRYPTO:
		loc = time.UTC
	default:
		loc = locCST
	}
	local := time.UnixMilli(tsMs).In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC).Unix() / 86400
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if (a^b) < 0 && a%b != 0 {
		q--
	}
	return q
}

func (e *KlineEngine) recordEmitted() {
	if e.metrics != nil && e.metrics.KlineEmitted != nil {
		e.metrics.KlineEmitted.WithLabelValues().Inc()
	}
}

func (e *KlineEngine) recordLateDropped() {
	if e.metrics != nil && e.metrics.LateDropped != nil {
		e.metrics.LateDropped.WithLabelValues().Inc()
	}
}
