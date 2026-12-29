package domain

import (
	"testing"
	"time"
)

func TestTemplateRendererRuleVars(t *testing.T) {
	r := NewTemplateRenderer()
	ts := time.Date(2026, 12, 15, 10, 30, 0, 0, time.Local).UnixMilli()
	vars := BuildRuleTemplateVars("A_SHARE", "600519", "突破上轨", `{"price":1512.5,"changeRate":3.45}`, ts)
	if vars.EventType != "rule_alert" || vars.Count != "1" || vars.SymbolsText != "600519" ||
		vars.RadarName != "" || vars.Name != "" || vars.Price != "1512.50" || vars.Pct != "+3.45%" {
		t.Fatalf("unexpected rule vars: %+v", vars)
	}
	got := r.Render("[{{event_type}}] {{market}} {{symbol}} {{price}} {{pct}} {{title}} ({{count}}) {{unknown}}", vars)
	want := "[rule_alert] A_SHARE 600519 1512.50 +3.45% 突破上轨 (1) {{unknown}}"
	if got != want {
		t.Fatalf("rendered = %q, want %q", got, want)
	}
}

func TestTemplateRendererRadarVars(t *testing.T) {
	r := NewTemplateRenderer()
	ts := time.Date(2026, 12, 15, 10, 30, 0, 0, time.Local).UnixMilli()
	items := []RadarSymbolSnapshot{
		{Symbol: "600519", Name: "贵州茅台", Last: 1500.0, Pct: 4.2},
		{Symbol: "000858", Name: "五粮液", Last: 150.5, Pct: 2.1},
	}
	vars := BuildRadarTemplateVars("均线多头", "radar_enter", "A_SHARE", items, ts)
	if vars.Symbol != "600519" || vars.Name != "贵州茅台" || vars.Price != "1500.00" ||
		vars.Pct != "+4.20%" || vars.Title != "均线多头" || vars.Detail != vars.SymbolsText ||
		vars.Count != "2" || vars.RadarName != "均线多头" {
		t.Fatalf("unexpected radar vars: %+v", vars)
	}
	got := r.Render("【{{radar_name}}】{{event_type}} 命中 {{count}} 只，领涨 {{name}}({{symbol}}) {{price}} {{pct}}", vars)
	want := "【均线多头】radar_enter 命中 2 只，领涨 贵州茅台(600519) 1500.00 +4.20%"
	if got != want {
		t.Fatalf("rendered = %q, want %q", got, want)
	}
}

func TestTemplateVarsHasExactlyTwelveKeys(t *testing.T) {
	m := TemplateVars{}.ToMap()
	if len(m) != 12 {
		t.Fatalf("want 12 template vars, got %d", len(m))
	}
	for _, key := range []string{
		"event_type", "market", "trigger_time", "symbol", "name", "price",
		"pct", "title", "detail", "radar_name", "count", "symbols_text",
	} {
		if _, ok := m[key]; !ok {
			t.Fatalf("missing template var %q", key)
		}
	}
}
