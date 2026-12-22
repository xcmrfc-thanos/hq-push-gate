// Package transport RUM 采集 HTTP 接入层：POST /api/v1/rum + 健康检查/指标。
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/rum-collector/internal/config"
)

const (
	// 事件类型：与前端 apps/{pc-web,h5}/src/rum.ts 保持契约一致。
	TypePageLoad           = "page_load"
	TypeFirstScreen        = "first_screen"
	TypeJSError            = "js_error"
	TypeUnhandledRejection = "unhandledrejection"
	TypeAPIFailure         = "api_failure"

	maxDuration = 600_000 // 10 分钟，超过视为异常数据
)

var (
	validTypes = map[string]struct{}{
		TypePageLoad:           {},
		TypeFirstScreen:        {},
		TypeJSError:            {},
		TypeUnhandledRejection: {},
		TypeAPIFailure:         {},
	}
	// first_screen 指标名白名单（防止高基数标签被客户端任意构造）。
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
)

// Event 前端上报事件（JSON）。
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

type rumMetrics struct {
	pageLoads      *prometheus.CounterVec
	pageLoadSecs   *prometheus.HistogramVec
	firstScreenSec *prometheus.HistogramVec
	jsErrors       *prometheus.CounterVec
	apiFailures    *prometheus.CounterVec
	events         *prometheus.CounterVec
	rejected       *prometheus.CounterVec
}

type server struct {
	cfg      config.Config
	rum      *rumMetrics
	wildcard bool
	origins  map[string]struct{}
}

// NewRouter 构建完整 HTTP 路由：/api/v1/rum、/healthz、/readyz、/metrics。
func NewRouter(cfg config.Config, m *obs.Metrics) http.Handler {
	s := &server{
		cfg:     cfg,
		origins: make(map[string]struct{}, len(cfg.AllowedOrigins)),
		rum: &rumMetrics{
			pageLoads: m.Counter("rum_page_loads_total", "前端页面加载上报数", "app"),
			pageLoadSecs: m.Histogram("rum_page_load_seconds", "前端页面加载耗时（秒）",
				[]float64{0.1, 0.25, 0.5, 1, 2, 3, 5, 8, 10, 15, 30}, "app"),
			firstScreenSec: m.Histogram("rum_first_screen_seconds", "前端首屏/绘制耗时（秒）",
				[]float64{0.1, 0.25, 0.5, 1, 1.5, 2, 3, 5, 8, 10}, "app", "metric"),
			jsErrors:    m.Counter("rum_js_errors_total", "前端 JS 错误/未处理 rejection 数", "app", "kind"),
			apiFailures: m.Counter("rum_api_failures_total", "前端 API 请求失败数", "app", "status_class"),
			events:      m.Counter("rum_events_total", "RUM 接收事件总数", "app", "type"),
			rejected:    m.Counter("rum_events_rejected_total", "RUM 拒绝事件数", "reason"),
		},
	}
	for _, o := range cfg.AllowedOrigins {
		o = strings.TrimSpace(o)
		if o == "*" {
			s.wildcard = true
			continue
		}
		if o != "" {
			s.origins[strings.TrimRight(o, "/")] = struct{}{}
		}
	}
	mux := http.NewServeMux()
	mux.Handle("/api/v1/rum", s.cors(http.HandlerFunc(s.handleRum)))
	m.Register(mux, func(context.Context) bool { return true })
	// 入站统一接入 trace_id 传播 + OTel Server Span（X-Trace-Id 与 W3C traceparent）。
	return obs.TraceMiddleware(mux)
}

// handleRum 接收单条 RUM 事件；成功返回 204（便于 navigator.sendBeacon）。
func (s *server) handleRum(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST, OPTIONS")
		s.reject(w, http.StatusMethodNotAllowed, "bad_method", "method not allowed")
		return
	}
	maxBody := s.cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 32 * 1024
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.reject(w, http.StatusRequestEntityTooLarge, "too_large", "request body too large")
			return
		}
		s.reject(w, http.StatusBadRequest, "read_error", "read body failed")
		return
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		s.reject(w, http.StatusBadRequest, "bad_json", "empty body")
		return
	}
	var ev Event
	if err := json.Unmarshal(body, &ev); err != nil {
		s.reject(w, http.StatusBadRequest, "bad_json", "invalid json")
		return
	}
	if err := s.record(&ev); err != nil {
		s.reject(w, http.StatusBadRequest, err.Error(), "invalid event")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type validationError string

func (e validationError) Error() string { return string(e) }

func (s *server) record(ev *Event) error {
	ev.Type = strings.ToLower(strings.TrimSpace(ev.Type))
	if _, ok := validTypes[ev.Type]; !ok {
		return validationError("invalid_type")
	}
	app := appLabel(ev.App)

	switch ev.Type {
	case TypePageLoad:
		if ev.DurationMS < 0 || ev.DurationMS > maxDuration {
			return validationError("bad_field")
		}
		s.rum.pageLoads.WithLabelValues(app).Inc()
		if ev.DurationMS > 0 {
			s.rum.pageLoadSecs.WithLabelValues(app).Observe(ev.DurationMS / 1000)
		}
	case TypeFirstScreen:
		if ev.DurationMS < 0 || ev.DurationMS > maxDuration {
			return validationError("bad_field")
		}
		metric := strings.ToLower(strings.TrimSpace(ev.Metric))
		if _, ok := validFirstScreenMetrics[metric]; !ok {
			metric = "first_screen"
		}
		s.rum.firstScreenSec.WithLabelValues(app, metric).Observe(ev.DurationMS / 1000)
	case TypeJSError, TypeUnhandledRejection:
		kind := ev.Type
		s.rum.jsErrors.WithLabelValues(app, kind).Inc()
	case TypeAPIFailure:
		class := strings.ToLower(strings.TrimSpace(ev.StatusClass))
		if class == "" {
			class = statusClass(ev.Status)
		}
		if _, ok := validStatusClasses[class]; !ok {
			class = "other"
		}
		s.rum.apiFailures.WithLabelValues(app, class).Inc()
	}
	s.rum.events.WithLabelValues(app, ev.Type).Inc()
	return nil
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

// allowedApps 前端应用白名单：未授权的 app 值统一归并为 other，避免公开 RUM 端点被刷出高基数标签。
var allowedApps = map[string]bool{
	"pc-web": true, "pc": true, "h5": true, "admin": true,
}

func appLabel(v string) string {
	a := sanitizeLabel(v, "unknown")
	if allowedApps[a] {
		return a
	}
	return "other"
}

// sanitizeLabel 把客户端传入的 app 名限制为低基数安全标签：仅允许字母数字/下划线/连字符，最长 32。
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

func (s *server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/")
		if origin != "" {
			if !s.originAllowed(origin) {
				s.reject(w, http.StatusForbidden, "bad_origin", "origin not allowed")
				return
			}
			if s.wildcard {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			} else {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Add("Vary", "Origin")
			}
			w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) originAllowed(origin string) bool {
	if s.wildcard {
		return true
	}
	_, ok := s.origins[origin]
	return ok
}

func (s *server) reject(w http.ResponseWriter, status int, reason, msg string) {
	s.rum.rejected.WithLabelValues(reason).Inc()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": status * 100, "msg": msg})
}
