package domain

import "strings"

// 支持的前端 RUM 事件类型常量。
const (
	// RumTypePageLoad 页面完整加载耗时事件。
	RumTypePageLoad = "page_load"
	// RumTypeFirstScreen 首屏/核心绘制指标事件。
	RumTypeFirstScreen = "first_screen"
	// RumTypeJSError 前端运行时未捕获异常事件。
	RumTypeJSError = "js_error"
	// RumTypeUnhandledRejection 未处理 Promise rejection 事件。
	RumTypeUnhandledRejection = "unhandledrejection"
	// RumTypeAPIFailure 前端 API 调用失败事件。
	RumTypeAPIFailure = "api_failure"

	maxRumDurationMS = 600_000 // 10 分钟上限，超过视为异常数据
)

var (
	validRumTypes = map[string]struct{}{
		RumTypePageLoad:           {},
		RumTypeFirstScreen:        {},
		RumTypeJSError:            {},
		RumTypeUnhandledRejection: {},
		RumTypeAPIFailure:         {},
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
	allowedRumApps = map[string]bool{
		"pc-web": true, "pc": true, "h5": true, "admin": true,
	}
)

// RumValidationError 表示客户端上报载荷校验失败的原因码（用于拒绝计数标签）。
type RumValidationError string

// Error 返回校验失败原因码。
func (e RumValidationError) Error() string { return string(e) }

// RumEvent 表示单条前端 RUM 上报事件（JSON）。
type RumEvent struct {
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

// NormalizedRumEvent 保存校验通过且已完成低基数标签归一化的 RUM 事件数据。
type NormalizedRumEvent struct {
	App         string
	Type        string
	Metric      string
	StatusClass string
	DurationSec float64
}

// ValidateAndNormalize 校验事件合法性并返回低基数标签归一化结果。
func (ev *RumEvent) ValidateAndNormalize() (NormalizedRumEvent, error) {
	if ev == nil {
		return NormalizedRumEvent{}, RumValidationError("bad_field")
	}
	typ := strings.ToLower(strings.TrimSpace(ev.Type))
	if _, ok := validRumTypes[typ]; !ok {
		return NormalizedRumEvent{}, RumValidationError("invalid_type")
	}
	out := NormalizedRumEvent{
		App:  rumAppLabel(ev.App),
		Type: typ,
	}
	switch typ {
	case RumTypePageLoad:
		if ev.DurationMS < 0 || ev.DurationMS > maxRumDurationMS {
			return NormalizedRumEvent{}, RumValidationError("bad_field")
		}
		out.DurationSec = ev.DurationMS / 1000
	case RumTypeFirstScreen:
		if ev.DurationMS < 0 || ev.DurationMS > maxRumDurationMS {
			return NormalizedRumEvent{}, RumValidationError("bad_field")
		}
		metric := strings.ToLower(strings.TrimSpace(ev.Metric))
		if _, ok := validFirstScreenMetrics[metric]; !ok {
			metric = "first_screen"
		}
		out.Metric = metric
		out.DurationSec = ev.DurationMS / 1000
	case RumTypeAPIFailure:
		class := strings.ToLower(strings.TrimSpace(ev.StatusClass))
		if class == "" {
			class = rumStatusClass(ev.Status)
		}
		if _, ok := validStatusClasses[class]; !ok {
			class = "other"
		}
		out.StatusClass = class
	}
	return out, nil
}

func rumStatusClass(status int) string {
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

func rumAppLabel(v string) string {
	a := sanitizeRumLabel(v, "unknown")
	if allowedRumApps[a] {
		return a
	}
	return "other"
}

func sanitizeRumLabel(v, fallback string) string {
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
