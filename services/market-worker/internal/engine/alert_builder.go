package engine

import (
	"encoding/json"
	"math"
	"strconv"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
)

// ToQuoteSnapshot 将 protobuf Tick 转换为引擎内部 QuoteSnapshot（等价于 AlertEventBuilder.toQuoteSnapshot）。
func ToQuoteSnapshot(tick *hqv1.Tick, ts int64) QuoteSnapshot {
	high := tick.High
	low := tick.Low
	return QuoteSnapshot{
		Last:       tick.LastPrice,
		PreClose:   tick.PreClose,
		High:       high,
		Low:        low,
		Volume:     tick.Volume,
		Amount:     tick.Amount,
		TsMs:       ts,
		HasHighLow: high > 0 && low > 0 && high >= low,
	}
}

type standardAlertDetail struct {
	RuleType   string  `json:"rule_type"`
	Last       float64 `json:"last"`
	PreClose   float64 `json:"pre_close"`
	ChangeRate float64 `json:"changeRate"`
	TS         int64   `json:"ts"`
}

type spikeAlertDetail struct {
	RuleType   string  `json:"rule_type"`
	Spike      bool    `json:"spike"`
	Direction  string  `json:"direction"`
	WindowSec  int     `json:"window_sec"`
	WindowPct  float64 `json:"window_pct"`
	ChangeRate float64 `json:"changeRate"`
	Ref        float64 `json:"ref"`
	Last       float64 `json:"last"`
	TS         int64   `json:"ts"`
}

// BuildStandardAlert 构造常规价格/指标告警事件（与 AlertEventBuilder.standardAlert 字段级一致）。
func BuildStandardAlert(
	rule *hqv1.RuleMsg, tick *hqv1.Tick, ts, nowSec, seq int64, traceID string,
) *hqv1.AlertEvent {
	preClose := tick.PreClose
	last := tick.LastPrice
	changeRate := 0.0
	if preClose > 0 {
		changeRate = (last - preClose) / preClose * 100.0
	}
	detailBytes, _ := json.Marshal(standardAlertDetail{
		RuleType:   rule.Type.String(),
		Last:       round4(last),
		PreClose:   round4(preClose),
		ChangeRate: round4(changeRate),
		TS:         tick.TimestampMs,
	})
	return &hqv1.AlertEvent{
		EventId:    buildEventID(rule, ts, nowSec, seq),
		RuleId:     rule.RuleId,
		Version:    rule.Version,
		Market:     rule.Market,
		Symbol:     rule.Symbol,
		Title:      rule.Symbol + " 价格预警",
		DetailJson: string(detailBytes),
		TriggerTs:  ts,
		TraceId:    traceID,
	}
}

// BuildSpikeAlert 构造短时脉冲告警事件（与 AlertEventBuilder.spikeAlert 字段级一致）。
func BuildSpikeAlert(
	rule *hqv1.RuleMsg, dir string, windowSec int, refPrice, lastPrice float64,
	ts, nowSec, seq int64, traceID string,
) *hqv1.AlertEvent {
	windowPct := (lastPrice - refPrice) / refPrice * 100.0
	falling := windowPct < 0 && dir != "up"
	suffix := " 快速拉升"
	if dir == "down" || falling {
		suffix = " 快速跳水"
	}
	pct := round4(windowPct)
	detailBytes, _ := json.Marshal(spikeAlertDetail{
		RuleType:   hqv1.RuleType_PCT_CHANGE.String(),
		Spike:      true,
		Direction:  dir,
		WindowSec:  windowSec,
		WindowPct:  pct,
		ChangeRate: pct,
		Ref:        round4(refPrice),
		Last:       round4(lastPrice),
		TS:         ts,
	})
	return &hqv1.AlertEvent{
		EventId:    buildEventID(rule, ts, nowSec, seq),
		RuleId:     rule.RuleId,
		Version:    rule.Version,
		Market:     rule.Market,
		Symbol:     rule.Symbol,
		Title:      rule.Symbol + suffix,
		DetailJson: string(detailBytes),
		TriggerTs:  ts,
		TraceId:    traceID,
	}
}

func buildEventID(rule *hqv1.RuleMsg, tsMs, nowSec, seq int64) string {
	base := "r" + rule.RuleId + "-v" + strconv.FormatInt(rule.Version, 10) + "-w"
	if rule.CooldownSec > 0 {
		return base + strconv.FormatInt(nowSec, 10)
	}
	return base + strconv.FormatInt(tsMs, 10) + "-" + strconv.FormatInt(seq, 10)
}

func round4(v float64) float64 {
	if !isFinite(v) {
		return 0.0
	}
	r := math.Round(v*10_000.0) / 10_000.0
	if r == 0 {
		return 0.0
	}
	return r
}
