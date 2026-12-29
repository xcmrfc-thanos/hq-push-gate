// Package domain 定义前端 RUM 上报领域模型、事件校验与低基数标签归一化规则（规范见 docs/ops/observability/rum.md）。
package domain

import "strings"

// 支持的前端 RUM 事件类型常量。
const (
	// TypePageLoad 页面完整加载耗时事件。
	TypePageLoad = "page_load"
	// TypeFirstScreen 首屏/核心绘制指标事件。
	TypeFirstScreen = "first_screen"
	// TypeJSError 前端运行时未捕获异常事件。
	TypeJSError = "js_error"
	// TypeUnhandledRejection 未处理 Promise rejection 事件。
	TypeUnhandledRejection = "unhandledrejection"
	// TypeAPIFailure 前端 API 调用失败事件。
	TypeAPIFailure = "api_failure"

	maxDurationMS = 600_000 // 10 分钟上限，超过视为异常数据
)

var (
	validTypes = map[string]struct{}{
		TypePageLoad:           {},
		TypeFirstScreen:        {},
		TypeJSError:            {},
		TypeUnhandledRejection: {},
		TypeAPIFailure:         {},
	}
	validFirstScreenMetrics = map[string]struct{}{
		"fp":                 {},
		"fcp":                {},
		"lcp":                {},
		"dom_content_loaded": {},
		"first_screen":       {},
	}
	validStatusClasses = map[string]struct{}{
		"2xx": {}, "3xx": {}, "4xx": {}, "5xx": {}, "network": {}, "timeout": {}, "other": {},
	}
	allowedApps = map[string]bool{
		"pc-web": true, "pc": true, "h5": true, "admin": true,
	}
)

// ValidationError 表示客户端上报载荷校验失败的原因码（用于拒绝计数标签）。
type ValidationError string

// Error 返回校验失败原因码。
func (e ValidationError) Error() string { return string(e) }

// Event 表示单条前端 RUM 上报事件（JSON）。
type Event struct {
	App         string  `json:"app"`
	Type        string  `json:"type"`
	Path        string  `json:"path,omitempty"`
	Metric      string  `json:"metric,omitempty"`
	DurationMS  float64 `json:"duration_ms,omitempty"`
	Message     string  `json:"message,omitempty"`
	Source      string  `json:"source,omitempty"`
	Line        int     `json:"line,omitempty"`
	Col         int     `json:"col,omitempty"`
	Method      string  `json:"method,omitempty"`
	Endpoint    string  `json:"endpoint,omitempty"`
	Status      int     `json:"status,omitempty"`
	StatusClass string  `json:"status_class,omitempty"`
	TS          int64   `json:"ts,omitempty"`
}

// NormalizedEvent 保存校验通过且已完成低基数标签归一化的 RUM 事件数据。
type NormalizedEvent struct {
	App         string
	Type        string
	Metric      string
	StatusClass string
	DurationSec float64
}

// ValidateAndNormalize 校验事件合法性并返回低基数标签归一化结果。
func (ev *Event) ValidateAndNormalize() (NormalizedEvent, error) {
	if ev == nil {
		return NormalizedEvent{}, ValidationError("bad_field")
	}
	typ := strings.ToLower(strings.TrimSpace(ev.Type))
	if _, ok := validTypes[typ]; !ok {
		return NormalizedEvent{}, ValidationError("invalid_type")
	}
	out := NormalizedEvent{
		App:  appLabel(ev.App),
		Type: typ,
	}
	switch typ {
	case TypePageLoad:
		if ev.DurationMS < 0 || ev.DurationMS > maxDurationMS {
			return NormalizedEvent{}, ValidationError("bad_field")
		}
		out.DurationSec = ev.DurationMS / 1000
	case TypeFirstScreen:
		if ev.DurationMS < 0 || ev.DurationMS > maxDurationMS {
			return NormalizedEvent{}, ValidationError("bad_field")
		}
		metric := strings.ToLower(strings.TrimSpace(ev.Metric))
		if _, ok := validFirstScreenMetrics[metric]; !ok {
			metric = "first_screen"
		}
		out.Metric = metric
		out.DurationSec = ev.DurationMS / 1000
	case TypeAPIFailure:
		class := strings.ToLower(strings.TrimSpace(ev.StatusClass))
		if class == "" {
			class = statusClass(ev.Status)
		}
		if _, ok := validStatusClasses[class]; !ok {
			class = "other"
		}
		out.StatusClass = class
	}
	return out, nil
}

func statusClass(status int) string {
	switch {
	case status <= 0:
		return "network"
	case status >= 500:
		return "5xx"
	case status >= 400:
		return "4xx"
	case status >= 300:
		return "3xx"
	case status >= 200:
		return "2xx"
	default:
		return "other"
	}
}

func appLabel(v string) string {
	a := sanitizeLabel(v, "unknown")
	if allowedApps[a] {
		return a
	}
	return "other"
}

func sanitizeLabel(v, fallback string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return fallback
	}
	out := make([]rune, 0, len(v))
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			out = append(out, r)
		default:
			return fallback
		}
		if len(out) >= 32 {
			break
		}
	}
	if len(out) == 0 {
		return fallback
	}
	return string(out)
}
