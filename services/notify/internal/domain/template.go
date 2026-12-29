package domain

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// TemplateVars 规则告警与策略雷达共享的统一 12 变量模板模型。
type TemplateVars struct {
	EventType   string
	Market      string
	TriggerTime string
	Symbol      string
	Name        string
	Price       string
	Pct         string
	Title       string
	Detail      string
	RadarName   string
	Count       string
	SymbolsText string
}

// ToMap 返回全部 12 个标准模板变量的键值映射。
func (v TemplateVars) ToMap() map[string]string {
	return map[string]string{
		"event_type":   v.EventType,
		"market":       v.Market,
		"trigger_time": v.TriggerTime,
		"symbol":       v.Symbol,
		"name":         v.Name,
		"price":        v.Price,
		"pct":          v.Pct,
		"title":        v.Title,
		"detail":       v.Detail,
		"radar_name":   v.RadarName,
		"count":        v.Count,
		"symbols_text": v.SymbolsText,
	}
}

// RadarSymbolSnapshot 策略雷达标的快照（用于统一模板变量构建与默认文案格式化）。
type RadarSymbolSnapshot struct {
	Symbol    string  `json:"symbol"`
	Name      string  `json:"name,omitempty"`
	Last      float64 `json:"last"`
	Pct       float64 `json:"pct"`
	Amount    float64 `json:"amount,omitempty"`
	HitReason string  `json:"hit_reason,omitempty"`
}

// TemplateRenderer 无代码执行风险的确定性模板渲染器，规则告警与策略雷达共用。
type TemplateRenderer struct{}

// NewTemplateRenderer 创建统一模板渲染器实例。
func NewTemplateRenderer() *TemplateRenderer { return &TemplateRenderer{} }

// Render 将 tmpl 中的 {{key}} 占位符替换为 vars 中的对应值；未识别占位符原样保留。
func (r *TemplateRenderer) Render(tmpl string, vars TemplateVars) string {
	return RenderTemplateMap(tmpl, vars.ToMap())
}

// RenderTemplateMap 执行纯静态占位符替换，绝不执行脚本或表达式。
func RenderTemplateMap(tmpl string, vars map[string]string) string {
	if tmpl == "" || len(vars) == 0 {
		return tmpl
	}
	pairs := make([]string, 0, len(vars)*2)
	for k, v := range vars {
		pairs = append(pairs, "{{"+k+"}}", v)
	}
	return strings.NewReplacer(pairs...).Replace(tmpl)
}

// BuildRuleTemplateVars 构造规则告警的统一 12 变量上下文：
// event_type="rule_alert"、count="1"、symbols_text=symbol、radar_name=""、name=""，
// price 与 pct 在 detailJSON 含有对应数值字段时自动提取。
func BuildRuleTemplateVars(market, symbol, title, detailJSON string, triggerMs int64) TemplateVars {
	price, pct := extractRuleMetrics(detailJSON)
	return TemplateVars{
		EventType:   "rule_alert",
		Market:      market,
		TriggerTime: time.UnixMilli(triggerMs).Format("2006-01-02 15:04:05"),
		Symbol:      symbol,
		Name:        "",
		Price:       price,
		Pct:         pct,
		Title:       title,
		Detail:      detailJSON,
		RadarName:   "",
		Count:       "1",
		SymbolsText: symbol,
	}
}

// BuildRadarTemplateVars 构造策略雷达的统一 12 变量上下文：
// symbol/name/price/pct 取首条标的 items[0]，title=radarName，detail=symbolsText。
func BuildRadarTemplateVars(radarName, eventType, market string, items []RadarSymbolSnapshot, triggerMs int64) TemplateVars {
	symbolsText := formatRadarSymbolLines(items)
	vars := TemplateVars{
		EventType:   eventType,
		Market:      market,
		TriggerTime: time.UnixMilli(triggerMs).Format("2006-01-02 15:04:05"),
		Title:       radarName,
		Detail:      symbolsText,
		RadarName:   radarName,
		Count:       strconv.Itoa(len(items)),
		SymbolsText: symbolsText,
	}
	if len(items) > 0 {
		vars.Symbol = items[0].Symbol
		vars.Name = items[0].Name
		vars.Price = fmt.Sprintf("%.2f", items[0].Last)
		vars.Pct = fmt.Sprintf("%+.2f%%", items[0].Pct)
	}
	return vars
}

func formatRadarSymbolLines(items []RadarSymbolSnapshot) string {
	limit := len(items)
	if limit > 10 {
		limit = 10
	}
	lines := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		it := items[i]
		lbl := it.Symbol
		if it.Name != "" {
			lbl = it.Name + "(" + it.Symbol + ")"
		}
		lines = append(lines, fmt.Sprintf("%s %.2f (%+.2f%%)", lbl, it.Last, it.Pct))
	}
	return strings.Join(lines, "\n")
}

func extractRuleMetrics(detailJSON string) (price, pct string) {
	if strings.TrimSpace(detailJSON) == "" {
		return "", ""
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(detailJSON), &payload); err != nil {
		return "", ""
	}
	if v, ok := firstFloat(payload, "price", "last"); ok {
		price = fmt.Sprintf("%.2f", v)
	}
	if v, ok := firstFloat(payload, "pct", "changeRate"); ok {
		pct = fmt.Sprintf("%+.2f%%", v)
	}
	return price, pct
}

func firstFloat(m map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		raw, exists := m[k]
		if !exists || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case float64:
			return v, true
		case string:
			if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				return parsed, true
			}
		}
	}
	return 0, false
}
