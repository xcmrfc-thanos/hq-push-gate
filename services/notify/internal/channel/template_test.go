package channel

import "testing"

func TestRenderTemplate(t *testing.T) {
	got := RenderTemplate("【{{radar_name}}】命中 {{count}} 只，领涨 {{first_name}}({{first_symbol}}) {{first_pct}} {{unknown}}", map[string]string{
		"radar_name":   "均线多头",
		"count":        "3",
		"first_name":   "贵州茅台",
		"first_symbol": "600519",
		"first_pct":    "+4.20%",
	})
	want := "【均线多头】命中 3 只，领涨 贵州茅台(600519) +4.20% {{unknown}}"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
