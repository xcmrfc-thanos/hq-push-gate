// Package eastmoney 东方财富免费行情 adapter（免账号，AKShare stock_zh_a_spot_em 同源接口）。
// 仅用于 U0/U1 联调与中小流量（docs/09 §5.1），生产主力源为 MiniQMT/商用源，只换 adapter。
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
	"sync/atomic"
	"time"

	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

// 允许请求的东财域名白名单（硬编码，防 SSRF）：
//   - push2 主域；夜间维护/CDN 黑洞时切换 push2delay（延时快照，AKShare 同款备选）
//   - 1m K线回补（push2his）在 kline-history 分支启用
var hosts = []string{"push2.eastmoney.com", "push2delay.eastmoney.com"}

const (
	pathQuote             = "/api/qt/ulist.np/get"
	timeout               = 4 * time.Second
	maxBodyLen            = 1 << 20 // 1MB，快照响应远小于此
	fallbackProbeInterval = 5 * time.Minute
)

// Client 东财 HTTP 客户端：固定 https + 域名白名单 + 镜像轮换（粘住最近成功域），
// 不做请求重试（退避由 Poller 负责）。
type Client struct {
	http          *http.Client
	active        atomic.Int32 // hosts 下标：最近成功使用的镜像
	fallbackSince atomic.Int64 // 进入备源的时间（UnixNano；主域时为 0）
	now           func() time.Time
	log           *slog.Logger
}

func NewClient() *Client {
	return &Client{http: newHTTPClient(nil)}
}

func newHTTPClient(tr http.RoundTripper) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		Transport:     tr,
		CheckRedirect: checkRedirect,
	}
}

// checkRedirect 禁止跳转到白名单外域名（防开放重定向绕过 SSRF 白名单）。
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return fmt.Errorf("too many redirects")
	}
	if req.URL.Scheme != "https" || !allowedHost(req.URL.Hostname()) {
		return fmt.Errorf("redirect host %q not allowed", req.URL.Host)
	}
	return nil
}

// SetLogger 设置轮换/回切日志输出。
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

// Secid 东财证券标识：沪 1.code，深 0.code，北交所 0.code（仅支持 A_SHARE 六位代码）。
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

// flexFloat 兼容东财数值字段：正常数字、缺数时返回 "-" 或 null（停牌/无数据）。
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

// present 数值有效（非 "-" 缺数且大于 0）。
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
			Volume   flexFloat `json:"f5"` // 手（股票 1 手 = 100 股）
			Amount   flexFloat `json:"f6"` // 元
			TS       int64     `json:"f124"`
		} `json:"diff"`
	} `json:"data"`
}

// exchange 由市场号+代码推断交易所。
func exchange(market int, code string) string {
	if market == 1 {
		return "SSE"
	}
	if len(code) > 0 && (code[0] == '4' || code[0] == '8' || code[0] == '9') {
		return "BSE"
	}
	return "SZSE"
}

// Snapshot 批量拉取最新行情快照；缺失/停牌字段（"-"）的标的被跳过并返回跳过数。
// Volume 单位口径：东财 f5 为手，此处 ×100 转为股（与 tick_raw 全链路 volume=股 对齐）。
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
	q.Set("secids", joinSecids(secids))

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
		// 停牌/缺数标的：不产生 tick（避免污染标准化 rejected 指标）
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

func joinSecids(secids []string) string {
	out := ""
	for i, s := range secids {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}

// doMirror 从最近成功的镜像开始依次尝试白名单域名，全部失败才返回错误。
// 备源粘滞超过 fallbackProbeInterval 后优先探活主域，成功则回切主域。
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
			// 仅调用方主动取消/超时才早退；http.Client.Timeout 触发的 context.DeadlineExceeded
			// 属于普通探活失败，不能跳过重置计时器与后续备源逻辑。
			if ctx.Err() != nil {
				return nil, err
			}
			// 主域探活失败也重置计时器：避免 5 分钟后每次请求都重复撞挂掉的主域多等 4s 超时。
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
		// 仅调用方主动取消/超时早退；单次 HTTP client timeout 继续尝试其余镜像。
		if ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func (c *Client) do(ctx context.Context, host, path, rawQuery string) ([]byte, error) {
	// 出网前置校验：仅允许白名单 https 域名
	if !allowedHost(host) {
		return nil, fmt.Errorf("host %q not allowed", host)
	}
	u := &url.URL{Scheme: "https", Host: host, Path: path, RawQuery: rawQuery}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "hq-push-gate-dev/0.1")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyLen))
	if err != nil {
		return nil, err
	}
	return body, nil
}
