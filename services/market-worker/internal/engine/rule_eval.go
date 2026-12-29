// Package engine 提供与 Java rule-core 及 Flink 作业完全等价的 Go 轻量实时计算引擎：
// 规则条件解析校验、实时规则匹配（含板块涨跌停、脉冲滑窗、生命周期）与 1m 事件时间 K 线聚合。
package engine

import (
	"math"
	"strings"
	"time"
	_ "time/tzdata"
)

const (
	// TickTolerance 最小报价单位容差（元），与 BoardLimitPolicy.TICK_TOLERANCE 对齐。
	TickTolerance = 0.01
	// DefaultLimitMargin 未显式指定阈值时的默认提前预警裕度（%），与 BoardLimitPolicy.DEFAULT_LIMIT_MARGIN 对齐。
	DefaultLimitMargin = 0.2
)

var (
	locCST = mustLoadLoc("Asia/Shanghai", 8*3600)
	locHKT = mustLoadLoc("Asia/Hong_Kong", 8*3600)
	locNY  = mustLoadLoc("America/New_York", -5*3600)
)

func mustLoadLoc(name string, fallbackOffset int) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.FixedZone(name, fallbackOffset)
	}
	return loc
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// BoardLimitPolicy 板块涨跌停幅度策略函数（等价于 Java BoardLimitPolicy）。
type BoardLimitPolicy func(market, symbol string, st bool) float64

// IsAShare 判断市场是否为 A 股（空值默认按 A_SHARE 处理）。
func IsAShare(market string) bool {
	m := strings.TrimSpace(market)
	return m == "" || strings.EqualFold(m, "A_SHARE")
}

// DefaultBoardLimitPolicy 默认 A 股板块涨跌停策略：ST 5%，科创/创业 20%，北交所 30%，主板 10%，非 A 股 0%。
func DefaultBoardLimitPolicy(market, symbol string, st bool) float64 {
	if !IsAShare(market) {
		return 0.0
	}
	if st {
		return 5.0
	}
	sym := strings.TrimSpace(symbol)
	if strings.HasPrefix(sym, "688") || strings.HasPrefix(sym, "689") ||
		strings.HasPrefix(sym, "300") || strings.HasPrefix(sym, "301") {
		return 20.0
	}
	if strings.HasPrefix(sym, "43") || strings.HasPrefix(sym, "83") || strings.HasPrefix(sym, "92") {
		return 30.0
	}
	return 10.0
}

// ResolveThreshold 解析生效涨跌停阈值：显式阈值优先，否则回退 limitPct - DefaultLimitMargin。
func (p BoardLimitPolicy) ResolveThreshold(explicit *float64, market, symbol string, st bool) float64 {
	if explicit != nil {
		return *explicit
	}
	limit := p(market, symbol, st)
	if limit > 0 {
		return limit - DefaultLimitMargin
	}
	return 0.0
}

// IsLimitUp 判定是否触及涨停（含 0.01 元最小报价单位容差）。
func (BoardLimitPolicy) IsLimitUp(last, preClose, thresholdPct float64) bool {
	return last+TickTolerance >= preClose*(1.0+thresholdPct/100.0)
}

// IsLimitDown 判定是否触及跌停（含 0.01 元最小报价单位容差）。
func (BoardLimitPolicy) IsLimitDown(last, preClose, thresholdPct float64) bool {
	return last-TickTolerance <= preClose*(1.0-thresholdPct/100.0)
}

const (
	aMorningStart   = int64(9*3600+25*60) * 1e9
	aMorningEnd     = int64(11*3600+35*60) * 1e9
	aAfternoonStart = int64(13*3600) * 1e9
	aAfternoonEnd   = int64(15*3600+5*60) * 1e9

	hkMorningStart   = int64(9*3600+20*60) * 1e9
	hkMorningEnd     = int64(12*3600) * 1e9
	hkAfternoonStart = int64(13*3600) * 1e9
	hkAfternoonEnd   = int64(16*3600+5*60) * 1e9

	usOpen  = int64(9*3600+30*60) * 1e9
	usClose = int64(16*3600) * 1e9
)

func normalizeMarket(market string) string {
	m := strings.TrimSpace(market)
	if m == "" {
		return "A_SHARE"
	}
	return strings.ToUpper(m)
}

func marketZone(normalizedMarket string) *time.Location {
	switch normalizedMarket {
	case "HK":
		return locHKT
	case "US":
		return locNY
	case "CRYPTO":
		return time.UTC
	default:
		return locCST
	}
}

func dayNanos(t time.Time) int64 {
	return (int64(t.Hour())*3600+int64(t.Minute())*60+int64(t.Second()))*1e9 + int64(t.Nanosecond())
}

func inDayRange(ns, start, end int64) bool {
	return ns >= start && ns <= end
}

// IsTradingHours 判断指定毫秒时间戳是否处于指定市场的交易时段内（与 MarketCalendar.isTradingHours 等价）。
func IsTradingHours(market string, epochMs int64) bool {
	mkt := normalizeMarket(market)
	if mkt == "CRYPTO" {
		return true
	}
	local := time.UnixMilli(epochMs).In(marketZone(mkt))
	if wd := local.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return false
	}
	ns := dayNanos(local)
	switch mkt {
	case "HK":
		return inDayRange(ns, hkMorningStart, hkMorningEnd) || inDayRange(ns, hkAfternoonStart, hkAfternoonEnd)
	case "US":
		return inDayRange(ns, usOpen, usClose)
	default:
		return inDayRange(ns, aMorningStart, aMorningEnd) || inDayRange(ns, aAfternoonStart, aAfternoonEnd)
	}
}

// WithinTradingSession 按规则叠加 session（open/close/all）判定毫秒时间戳是否命中交易时段。
// session 为空或 "all" 时走零分配快路径直接返回 true。
func WithinTradingSession(market, session string, epochMs int64) bool {
	if session == "" || strings.EqualFold(session, "all") {
		return true
	}
	mkt := normalizeMarket(market)
	if mkt == "CRYPTO" {
		return true
	}
	sess := strings.ToLower(strings.TrimSpace(session))
	if sess == "" || sess == "all" {
		return true
	}
	local := time.UnixMilli(epochMs).In(marketZone(mkt))
	if wd := local.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return false
	}
	ns := dayNanos(local)
	switch sess {
	case "open":
		switch mkt {
		case "HK":
			return inDayRange(ns, hkMorningStart, hkMorningEnd)
		case "US":
			return inDayRange(ns, usOpen, usClose)
		default:
			return inDayRange(ns, aMorningStart, aMorningEnd)
		}
	case "close":
		switch mkt {
		case "HK":
			return inDayRange(ns, hkAfternoonStart, hkAfternoonEnd)
		case "US":
			return inDayRange(ns, usOpen, usClose)
		default:
			return inDayRange(ns, aAfternoonStart, aAfternoonEnd)
		}
	default:
		return false
	}
}

// LifecyclePolicy 规则叠加生命周期策略（once / session / expire_at）。
type LifecyclePolicy struct {
	Once       bool
	Session    string
	ExpireAtMs int64
}

// IsOnceBlocked 判断单次触发规则是否因已触发而被阻断。
func (p LifecyclePolicy) IsOnceBlocked(alreadyTriggered bool) bool {
	return p.Once && alreadyTriggered
}

// IsExpired 判断规则在给定毫秒时间戳下是否已过期。
func (p LifecyclePolicy) IsExpired(tsMs int64) bool {
	return p.ExpireAtMs > 0 && tsMs > p.ExpireAtMs
}

// WithinSession 判断给定毫秒时间戳是否处于本策略要求的市场交易时段内。
func (p LifecyclePolicy) WithinSession(market string, tsMs int64) bool {
	return WithinTradingSession(market, p.Session, tsMs)
}

// IsActive 按市场时区执行完整生命周期校验：once -> expire_at -> session。
func (p LifecyclePolicy) IsActive(tsMs int64, alreadyTriggered bool, market string) bool {
	if p.IsOnceBlocked(alreadyTriggered) || p.IsExpired(tsMs) {
		return false
	}
	return p.WithinSession(market, tsMs)
}

// QuoteSnapshot 不可变行情快照（等价于 Java QuoteSnapshot）。
type QuoteSnapshot struct {
	Last       float64
	PreClose   float64
	High       float64
	Low        float64
	Volume     float64
	Amount     float64
	TsMs       int64
	HasHighLow bool
}

// HasValidPrice 返回最新价是否为有限数值。
func (s QuoteSnapshot) HasValidPrice() bool { return isFinite(s.Last) }

// HasValidPreClose 返回最新价与昨收价是否均有效（昨收价大于 0）。
func (s QuoteSnapshot) HasValidPreClose() bool {
	return isFinite(s.Last) && isFinite(s.PreClose) && s.PreClose > 0
}

// PctChange 返回相对昨收价的涨跌幅（%）。
func (s QuoteSnapshot) PctChange() float64 { return (s.Last - s.PreClose) / s.PreClose * 100.0 }

// Amplitude 返回振幅（%）：有效高低价取 (high-low)/preClose*100，否则回退 |last-preClose|/preClose*100。
func (s QuoteSnapshot) Amplitude() float64 {
	if s.HasHighLow && isFinite(s.High) && isFinite(s.Low) && s.High > 0 && s.Low > 0 && s.High >= s.Low {
		return (s.High - s.Low) / s.PreClose * 100.0
	}
	return math.Abs(s.Last-s.PreClose) / s.PreClose * 100.0
}

// ConditionSpec 规则条件规约接口（高频实时路径零字符串分配匹配）。
type ConditionSpec interface {
	Matches(snap QuoteSnapshot, market, symbol string) bool
}

// PriceMode 价格比较模式。
type PriceMode int

const (
	PriceModeAbove PriceMode = iota
	PriceModeBelow
	PriceModeRange
)

// PriceSpec 价格类规则规约（ABOVE / BELOW / RANGE）。
type PriceSpec struct {
	Mode PriceMode
	Low  float64
	High float64
}

func (s *PriceSpec) Matches(snap QuoteSnapshot, _, _ string) bool {
	if !snap.HasValidPrice() {
		return false
	}
	switch s.Mode {
	case PriceModeAbove:
		return snap.Last > s.Low
	case PriceModeBelow:
		return snap.Last < s.Low
	case PriceModeRange:
		return snap.Last >= s.Low && snap.Last <= s.High
	default:
		return false
	}
}

// PctChangeSpec 涨跌幅与板块涨跌停规则规约（含脉冲窗口元数据）。
type PctChangeSpec struct {
	Threshold *float64
	Direction string // "up" / "down" / "both"
	Limit     bool
	ST        bool
	WindowSec int
	Policy    BoardLimitPolicy
}

// IsSpike 是否为带窗口秒数的短时脉冲规则。
func (s *PctChangeSpec) IsSpike() bool { return s.WindowSec > 0 }

// MatchesSpike 基于窗口基准价与最新价判定脉冲涨跌幅。
func (s *PctChangeSpec) MatchesSpike(basePrice, last float64) bool {
	if !isFinite(basePrice) || !isFinite(last) || basePrice <= 0 {
		return false
	}
	th := 0.0
	if s.Threshold != nil {
		th = *s.Threshold
	}
	pct := (last - basePrice) / basePrice * 100.0
	switch s.Direction {
	case "up":
		return pct >= th
	case "down":
		return pct <= -th
	default:
		return math.Abs(pct) >= th
	}
}

func (s *PctChangeSpec) Matches(snap QuoteSnapshot, market, symbol string) bool {
	if !snap.HasValidPreClose() {
		return false
	}
	if s.Limit {
		policy := s.Policy
		if policy == nil {
			policy = DefaultBoardLimitPolicy
		}
		if policy(market, symbol, s.ST) <= 0 {
			return false
		}
		th := policy.ResolveThreshold(s.Threshold, market, symbol, s.ST)
		hitUp := policy.IsLimitUp(snap.Last, snap.PreClose, th)
		hitDown := policy.IsLimitDown(snap.Last, snap.PreClose, th)
		switch s.Direction {
		case "up":
			return hitUp
		case "down":
			return hitDown
		default:
			return hitUp || hitDown
		}
	}
	if s.Threshold == nil {
		return false
	}
	pct := snap.PctChange()
	switch s.Direction {
	case "up":
		return pct >= *s.Threshold
	case "down":
		return pct <= -*s.Threshold
	default:
		return math.Abs(pct) >= *s.Threshold
	}
}

// IndicatorKind 支持的实时指标类型。
type IndicatorKind int

const (
	IndicatorVolume IndicatorKind = iota
	IndicatorAmount
	IndicatorPctRange
	IndicatorAmplitude
	IndicatorLimitUp
)

// IndicatorSpec 实时指标规约（VOLUME / AMOUNT / PCT_RANGE / AMPLITUDE / LIMIT_UP）。
type IndicatorSpec struct {
	Kind           IndicatorKind
	Op             string
	PrimaryValue   *float64
	SecondaryValue float64
	Direction      string
	ST             bool
	Policy         BoardLimitPolicy
}

func (s *IndicatorSpec) Matches(snap QuoteSnapshot, market, symbol string) bool {
	switch s.Kind {
	case IndicatorVolume:
		if !isFinite(snap.Volume) || s.PrimaryValue == nil {
			return false
		}
		if s.Op == ">" {
			return snap.Volume > *s.PrimaryValue
		}
		return s.Op == "<" && snap.Volume < *s.PrimaryValue
	case IndicatorAmount:
		return isFinite(snap.Amount) && s.Op == ">" && s.PrimaryValue != nil && snap.Amount > *s.PrimaryValue
	case IndicatorPctRange:
		if !snap.HasValidPreClose() || s.PrimaryValue == nil {
			return false
		}
		pct := snap.PctChange()
		if pct < *s.PrimaryValue || pct > s.SecondaryValue {
			return false
		}
		if s.Direction == "up" {
			return pct >= 0
		}
		return s.Direction != "down" || pct <= 0
	case IndicatorAmplitude:
		if !snap.HasValidPreClose() || s.PrimaryValue == nil {
			return false
		}
		amp := snap.Amplitude()
		switch s.Op {
		case ">":
			return amp > *s.PrimaryValue
		case ">=":
			return amp >= *s.PrimaryValue
		case "<":
			return amp < *s.PrimaryValue
		case "<=":
			return amp <= *s.PrimaryValue
		default:
			return false
		}
	case IndicatorLimitUp:
		if !snap.HasValidPreClose() {
			return false
		}
		policy := s.Policy
		if policy == nil {
			policy = DefaultBoardLimitPolicy
		}
		if policy(market, symbol, s.ST) <= 0 {
			return false
		}
		th := policy.ResolveThreshold(s.PrimaryValue, market, symbol, s.ST)
		return policy.IsLimitUp(snap.Last, snap.PreClose, th)
	default:
		return false
	}
}

// CompositeSpec 逻辑组合规约（ALL 逻辑与 / ANY 逻辑或，短路求值）。
type CompositeSpec struct {
	All      bool // true=ALL, false=ANY
	Children []ConditionSpec
}

func (s *CompositeSpec) Matches(snap QuoteSnapshot, market, symbol string) bool {
	if len(s.Children) == 0 {
		return false
	}
	if s.All {
		for _, child := range s.Children {
			if !child.Matches(snap, market, symbol) {
				return false
			}
		}
		return true
	}
	for _, child := range s.Children {
		if child.Matches(snap, market, symbol) {
			return true
		}
	}
	return false
}
