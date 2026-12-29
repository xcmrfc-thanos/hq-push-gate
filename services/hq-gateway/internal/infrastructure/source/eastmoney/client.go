// Package eastmoney 提供东方财富快照行情适配器（HTTPS 域名白名单 + 镜像容灾 + 频控退避）。
// 仅依赖领域模型与标准 HTTP 客户端，可与其他商用行情源策略平滑切换。
package eastmoney

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

// 允许访问的东财域名白名单（硬编码防 SSRF）：push2 主域与 push2delay 延时备域。
var hosts = []string{"push2.eastmoney.com", "push2delay.eastmoney.com"}

const (
	pathQuote             = "/api/qt/ulist.np/get"
	userAgent             = "hq-push-gate/1.0"
	timeout               = 4 * time.Second
	maxBodyLen            = 1 << 20 // 1MB，快照响应远小于此
	fallbackProbeInterval = 5 * time.Minute
)

// Client 东财 HTTP 快照客户端：固定 HTTPS、域名白名单校验与镜像粘滞轮换（退避由 Poller 控制）。
type Client struct {
	http          *http.Client
	active        atomic.Int32 // hosts 下标：最近成功使用的镜像
	fallbackSince atomic.Int64 // 进入备源的时间（UnixNano；主域时为 0）
	now           func() time.Time
	log           *slog.Logger
}

// NewClient 创建默认配置的东财 HTTP 客户端。
func NewClient() *Client {
	return &Client{http: newHTTPClient(nil)}
}

// NewClientWithTransport 使用自定义 http.RoundTripper 创建东财客户端（保留白名单重定向检查）。
func NewClientWithTransport(tr http.RoundTripper) *Client {
	return &Client{http: newHTTPClient(tr)}
}

func newHTTPClient(tr http.RoundTripper) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		Transport:     tr,
		CheckRedirect: checkRedirect,
	}
}

// checkRedirect 禁止跳转到白名单外域名或非 HTTPS 协议，防止开放重定向绕过 SSRF 防护。
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return fmt.Errorf("too many redirects")
	}
	if req.URL.Scheme != "https" || !allowedHost(req.URL.Hostname()) {
		return fmt.Errorf("redirect host %q not allowed", req.URL.Host)
	}
	return nil
}

// SetLogger 注入结构化日志器用于记录主备镜像切换与恢复。
func (c *Client) SetLogger(log *slog.Logger) { c.log = log }

func (c *Client) nowTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func allowedHost(h string) bool {
	for _, x := range hosts {
		if h == x {
			return true
		}
	}
	return false
}

// Secid 将六位 A 股代码映射为东财证券标识（沪 1.code，深/北 0.code）。
func Secid(symbol string) string {
	if len(symbol) != 6 {
		return ""
	}
	switch symbol[0] {
	case '6':
		return "1." + symbol
	case '0', '3', '4', '8', '9':
		return "0." + symbol
	}
	return ""
}

// flexFloat 解析东财数值字段，兼容停牌/缺数场景返回的 "-" 或 null。
type flexFloat float64

func (f *flexFloat) UnmarshalJSON(b []byte) error {
	s := string(b)
	if s == `"-"` || s == "null" {
		*f = 0
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	*f = flexFloat(v)
	return nil
}

func (f flexFloat) present() bool { return f > 0 }

type snapshotResp struct {
	Data *struct {
		Diff []struct {
			Code     string    `json:"f12"`
			Market   int       `json:"f13"` // 1=沪 0=深/北
			Last     flexFloat `json:"f2"`
			High     flexFloat `json:"f15"`
			Low      flexFloat `json:"f16"`
			Open     flexFloat `json:"f17"`
			PreClose flexFloat `json:"f18"`
			Volume   flexFloat `json:"f5"` // 手（1 手 = 100 股）
			Amount   flexFloat `json:"f6"` // 元
			TS       int64     `json:"f124"`
		} `json:"diff"`
	} `json:"data"`
}

func exchange(market int, code string) string {
	if market == 1 {
		return "SSE"
	}
	if len(code) > 0 && (code[0] == '4' || code[0] == '8' || code[0] == '9') {
		return "BSE"
	}
	return "SZSE"
}

// Snapshot 批量拉取最新行情快照；停牌或缺失字段的标的会被跳过并在第二个返回值计数。
// 成交量由手（f5）乘以 100 换算为股，与全链路 tick_raw 契约对齐。
func (c *Client) Snapshot(ctx context.Context, symbols []string) ([]*domain.Tick, int, error) {
	secids := make([]string, 0, len(symbols))
	for _, s := range symbols {
		if id := Secid(s); id != "" {
			secids = append(secids, id)
		}
	}
	if len(secids) == 0 {
		return nil, 0, fmt.Errorf("no valid symbols")
	}

	q := url.Values{}
	q.Set("fltt", "2")
	q.Set("invt", "2")
	q.Set("np", "1")
	q.Set("fields", "f2,f5,f6,f12,f13,f15,f16,f17,f18,f124")
	q.Set("secids", strings.Join(secids, ","))

	body, err := c.doMirror(ctx, pathQuote, q.Encode())
	if err != nil {
		return nil, 0, err
	}

	var resp snapshotResp
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, 0, fmt.Errorf("decode snapshot: %w", err)
	}
	if resp.Data == nil {
		return nil, 0, fmt.Errorf("empty snapshot data")
	}

	ticks := make([]*domain.Tick, 0, len(resp.Data.Diff))
	skipped := 0
	for _, d := range resp.Data.Diff {
		if d.Last.present() && d.PreClose.present() && d.TS > 0 {
			ticks = append(ticks, &domain.Tick{
				Market:      domain.MarketAShare,
				Symbol:      d.Code,
				Exchange:    exchange(d.Market, d.Code),
				TimestampMS: d.TS * 1000,
				LastPrice:   float64(d.Last),
				Open:        float64(d.Open),
				High:        float64(d.High),
				Low:         float64(d.Low),
				PreClose:    float64(d.PreClose),
				Volume:      float64(d.Volume) * 100,
				Amount:      float64(d.Amount),
			})
		} else {
			skipped++
		}
	}
	return ticks, skipped, nil
}

// doMirror 从最近成功的镜像开始轮询白名单域名；备源粘滞超过 fallbackProbeInterval 时优先探活主域。
func (c *Client) doMirror(ctx context.Context, path, rawQuery string) ([]byte, error) {
	n := int32(len(hosts))
	active := c.active.Load()
	if active != 0 {
		since := c.fallbackSince.Load()
		if since == 0 {
			since = c.nowTime().UnixNano()
			c.fallbackSince.Store(since)
		}
		if c.nowTime().Sub(time.Unix(0, since)) > fallbackProbeInterval {
			body, err := c.do(ctx, hosts[0], path, rawQuery)
			if err == nil {
				c.active.Store(0)
				c.fallbackSince.Store(0)
				if c.log != nil {
					c.log.Info("eastmoney primary recovered", "host", hosts[0])
				}
				return body, nil
			}
			if ctx.Err() != nil {
				return nil, err
			}
			c.fallbackSince.Store(c.nowTime().UnixNano())
		}
	}

	start := c.active.Load() % n
	if start < 0 {
		start = 0
	}
	var lastErr error
	for i := int32(0); i < n; i++ {
		idx := (start + i) % n
		host := hosts[idx]
		body, err := c.do(ctx, host, path, rawQuery)
		if err == nil {
			if idx == 0 {
				c.active.Store(0)
				c.fallbackSince.Store(0)
			} else {
				c.active.Store(idx)
				if c.fallbackSince.Load() == 0 {
					c.fallbackSince.Store(c.nowTime().UnixNano())
				}
			}
			return body, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func (c *Client) do(ctx context.Context, host, path, rawQuery string) ([]byte, error) {
	if !allowedHost(host) {
		return nil, fmt.Errorf("host %q not allowed", host)
	}
	u := &url.URL{Scheme: "https", Host: host, Path: path, RawQuery: rawQuery}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxBodyLen))
}
