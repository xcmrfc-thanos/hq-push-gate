package eastmoney

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// rtFunc 假 RoundTripper：不真正联网，返回预备好的响应（或错误），并可检查请求。
type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newClientWith(rt rtFunc) *Client {
	return &Client{http: newHTTPClient(rt)}
}

func respJSON(body string) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func TestSecid(t *testing.T) {
	cases := map[string]string{
		"600000": "1.600000", // 沪主板
		"688981": "1.688981", // 科创板
		"000001": "0.000001", // 深主板
		"300750": "0.300750", // 创业板
		"830799": "0.830799", // 北交所
		"AAPL":   "",         // 非六位/非 A 股代码不支持
		"60005":  "",
	}
	for sym, want := range cases {
		if got := Secid(sym); got != want {
			t.Errorf("Secid(%q)=%q want %q", sym, got, want)
		}
	}
}

const snapshotOK = `{
  "rc": 0,
  "data": {
    "total": 3,
    "diff": [
      {"f12":"600000","f13":1,"f2":12.34,"f15":12.5,"f16":12.1,"f17":12.2,"f18":12.0,"f5":12345,"f6":15230000,"f124":1725000000},
      {"f12":"000001","f13":0,"f2":"-","f15":"-","f16":"-","f17":"-","f18":10.5,"f5":"-","f6":"-","f124":1725000000},
      {"f12":"300750","f13":0,"f2":210.55,"f15":212.0,"f16":209.0,"f17":211.0,"f18":208.0,"f5":98765,"f6":207700000,"f124":1725000060}
    ]
  }
}`

func TestSnapshotParse(t *testing.T) {
	var gotPath, gotQuery string
	c := newClientWith(rtFunc(func(r *http.Request) (*http.Response, error) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		return respJSON(snapshotOK)
	}))

	ticks, skipped, err := c.Snapshot(context.Background(), []string{"600000", "000001", "300750", "BAD"})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if gotPath != pathQuote {
		t.Errorf("path=%q want %q", gotPath, pathQuote)
	}
	for _, key := range []string{"fltt=2", "np=1", "secids=1.600000%2C0.000001%2C0.300750"} {
		if !strings.Contains(gotQuery, key) {
			t.Errorf("query missing %q: %s", key, gotQuery)
		}
	}
	if len(ticks) != 2 {
		t.Fatalf("ticks=%d want 2（停牌标的应被跳过）", len(ticks))
	}
	if skipped != 1 {
		t.Errorf("skipped=%d want 1", skipped)
	}

	sh := ticks[0]
	if sh.Symbol != "600000" || sh.Exchange != "SSE" || sh.Market != 0 {
		t.Errorf("sh tick = %+v", sh)
	}
	if sh.LastPrice != 12.34 || sh.PreClose != 12.0 || sh.Open != 12.2 {
		t.Errorf("sh prices = %+v", sh)
	}
	if sh.Volume != 1234500 { // 手 → 股
		t.Errorf("volume=%v want 1234500", sh.Volume)
	}
	if sh.TimestampMS != 1725000000000 {
		t.Errorf("ts=%v want 1725000000000", sh.TimestampMS)
	}

	sz := ticks[1]
	if sz.Symbol != "300750" || sz.Exchange != "SZSE" {
		t.Errorf("sz tick = %+v", sz)
	}
}

func TestSnapshotAllowsOnlyWhitelistHost(t *testing.T) {
	c := newClientWith(rtFunc(func(*http.Request) (*http.Response, error) {
		t.Error("不应发出请求")
		return nil, errors.New("unreachable")
	}))
	// 直接通过 do 校验白名单（Snapshot 内部只使用白名单 host）
	if _, err := c.do(context.Background(), "evil.example.com", pathQuote, "a=1"); err == nil {
		t.Fatal("非白名单 host 应报错")
	}
}

func TestSnapshotHTTPError(t *testing.T) {
	c := newClientWith(rtFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusTooManyRequests, Body: io.NopCloser(strings.NewReader(""))}, nil
	}))
	if _, _, err := c.Snapshot(context.Background(), []string{"600000"}); err == nil {
		t.Fatal("429 应返回错误触发退避")
	}
}

func TestSnapshotInvalidCode(t *testing.T) {
	for _, sym := range []string{"BAD", ""} {
		_, _, err := newClientWith(nil).Snapshot(context.Background(), []string{sym})
		if err == nil {
			t.Errorf("无有效代码应报错: %q", sym)
		}
	}
}

func TestFlexFloat(t *testing.T) {
	var f flexFloat
	for in, want := range map[string]float64{
		"12.34": 12.34, `"-"`: 0, "null": 0, "0": 0,
	} {
		if err := f.UnmarshalJSON([]byte(in)); err != nil {
			t.Fatalf("Unmarshal(%s): %v", in, err)
		}
		if float64(f) != want {
			t.Errorf("Unmarshal(%s)=%v want %v", in, f, want)
		}
	}
	if err := f.UnmarshalJSON([]byte(`"abc"`)); err == nil {
		t.Error("非法值应报错")
	}
	_ = fmt.Sprint(f) // 保持 fmt 导入被使用
}

func TestSnapshotRejectsRedirectOutsideWhitelist(t *testing.T) {
	var hostsSeen []string
	c := newClientWith(rtFunc(func(r *http.Request) (*http.Response, error) {
		hostsSeen = append(hostsSeen, r.URL.Host)
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{"https://evil.example.com/steal"}},
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	}))
	if _, _, err := c.Snapshot(context.Background(), []string{"600000"}); err == nil {
		t.Fatal("redirect to non-whitelist host should be rejected")
	}
	for _, h := range hostsSeen {
		if !allowedHost(h) {
			t.Fatalf("redirect to non-whitelist host was followed: %q", h)
		}
	}
	if len(hostsSeen) == 0 {
		t.Fatal("expected initial whitelist requests")
	}
}

func TestSnapshotRecoversPrimaryAfterFallbackTimeout(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	primaryOK := false
	c := newClientWith(rtFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		seen = append(seen, r.URL.Host)
		ok := primaryOK
		mu.Unlock()
		if r.URL.Host == hosts[0] {
			if !ok {
				return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			return respJSON(snapshotOK)
		}
		return respJSON(snapshotOK)
	}))

	ctx := context.Background()
	// 第一次：主域失败 → 备源成功，进入备源粘滞态。
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("fallback snapshot: %v", err)
	}
	if got := c.active.Load(); got != 1 {
		t.Fatalf("active=%d want 1（备源）", got)
	}
	if c.fallbackSince.Load() == 0 {
		t.Fatal("fallbackSince should be recorded")
	}

	// 模拟备源粘滞超过 5 分钟；主域恢复后应优先探活主域并回切。
	mu.Lock()
	primaryOK = true
	seen = nil
	mu.Unlock()
	c.fallbackSince.Store(time.Now().Add(-fallbackProbeInterval - time.Minute).UnixNano())

	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("recovery snapshot: %v", err)
	}
	if got := c.active.Load(); got != 0 {
		t.Fatalf("active=%d want 0（回切主域）", got)
	}
	if c.fallbackSince.Load() != 0 {
		t.Fatalf("fallbackSince should be cleared, got %d", c.fallbackSince.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 || seen[0] != hosts[0] {
		t.Fatalf("expected primary probe first, got %v", seen)
	}
}

func TestSnapshotFailedPrimaryProbeResetsFallbackTimer(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	primaryRequests := 0
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	c := newClientWith(rtFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		seen = append(seen, r.URL.Host)
		isPrimary := r.URL.Host == hosts[0]
		if isPrimary {
			primaryRequests++
		}
		mu.Unlock()
		if isPrimary {
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return respJSON(snapshotOK)
	}))
	c.now = func() time.Time { return now }

	ctx := context.Background()
	// 第一次：主域失败 → 备源成功，进入备源粘滞态。
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	if primaryRequests != 1 {
		t.Fatalf("primaryRequests=%d want 1", primaryRequests)
	}
	if got := c.active.Load(); got != 1 {
		t.Fatalf("active=%d want 1（备源）", got)
	}

	// 推进 5m01s 触发主域探活；主域持续失败后应重置 fallbackSince。
	now = now.Add(fallbackProbeInterval + time.Second)
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("probe snapshot: %v", err)
	}
	if primaryRequests != 2 {
		t.Fatalf("primaryRequests=%d want 2（首次探活主域）", primaryRequests)
	}
	if got := time.Unix(0, c.fallbackSince.Load()); !got.Equal(now) {
		t.Fatalf("fallbackSince=%v want %v（探活失败后应重置）", got, now)
	}

	// 紧接着推进 10s 再请求：不应再次尝试主域，仅直连备源。
	mu.Lock()
	seen = nil
	mu.Unlock()
	now = now.Add(10 * time.Second)
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("follow-up snapshot: %v", err)
	}
	if primaryRequests != 2 {
		t.Fatalf("primaryRequests=%d want 2（重置后 10s 内不应探活主域）", primaryRequests)
	}
	mu.Lock()
	if len(seen) != 1 || seen[0] != hosts[1] {
		t.Fatalf("expected direct fallback only, got %v", seen)
	}
	seen = nil
	mu.Unlock()

	// 再推进 5m01s：才再次探活主域。
	now = now.Add(fallbackProbeInterval + time.Second)
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("second probe snapshot: %v", err)
	}
	if primaryRequests != 3 {
		t.Fatalf("primaryRequests=%d want 3（间隔满 5 分钟后再次探活）", primaryRequests)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 || seen[0] != hosts[0] {
		t.Fatalf("expected primary probe first, got %v", seen)
	}
}

func TestSnapshotPrimaryProbeClientTimeoutResetsFallbackAndUsesBackup(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	primaryRequests := 0
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	c := newClientWith(rtFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		seen = append(seen, r.URL.Host)
		isPrimary := r.URL.Host == hosts[0]
		if isPrimary {
			primaryRequests++
			n := primaryRequests
			mu.Unlock()
			if n == 1 {
				return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			// 模拟 http.Client.Timeout：请求上下文到期，但调用方 ctx 仍有效。
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		mu.Unlock()
		return respJSON(snapshotOK)
	}))
	c.now = func() time.Time { return now }
	c.http.Timeout = 20 * time.Millisecond

	ctx := context.Background()
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("initial fallback snapshot: %v", err)
	}
	if got := c.active.Load(); got != 1 {
		t.Fatalf("active=%d want 1（备源）", got)
	}

	// 超过探活间隔后主域探活发生 client timeout：应视为普通失败，重置 fallbackSince 并回退备源。
	now = now.Add(fallbackProbeInterval + time.Second)
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("client timeout should fall back to backup, got err: %v", err)
	}
	mu.Lock()
	gotPrimary := primaryRequests
	gotSeen := append([]string(nil), seen...)
	mu.Unlock()
	if gotPrimary != 2 {
		t.Fatalf("primaryRequests=%d want 2（探活一次）", gotPrimary)
	}
	if got := c.active.Load(); got != 1 {
		t.Fatalf("active=%d want 1（探活超时后留在备源）", got)
	}
	if got := time.Unix(0, c.fallbackSince.Load()); !got.Equal(now) {
		t.Fatalf("fallbackSince=%v want %v（client timeout 后应重置）", got, now)
	}
	if len(gotSeen) == 0 || gotSeen[0] != hosts[0] {
		t.Fatalf("expected primary probe first, got %v", gotSeen)
	}
}

func TestSnapshotCallerCancelDuringPrimaryProbeDoesNotResetFallback(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	primaryRequests := 0
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	c := newClientWith(rtFunc(func(r *http.Request) (*http.Response, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		mu.Lock()
		seen = append(seen, r.URL.Host)
		isPrimary := r.URL.Host == hosts[0]
		if isPrimary {
			primaryRequests++
		}
		mu.Unlock()
		if isPrimary {
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return respJSON(snapshotOK)
	}))
	c.now = func() time.Time { return now }

	if _, _, err := c.Snapshot(context.Background(), []string{"600000"}); err != nil {
		t.Fatalf("initial fallback snapshot: %v", err)
	}
	if got := c.active.Load(); got != 1 {
		t.Fatalf("active=%d want 1（备源）", got)
	}
	oldSince := c.fallbackSince.Load()

	mu.Lock()
	seen = nil
	mu.Unlock()
	now = now.Add(fallbackProbeInterval + time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("caller cancel should return context.Canceled, got %v", err)
	}
	if got := c.fallbackSince.Load(); got != oldSince {
		t.Fatalf("caller cancel must not reset fallbackSince, got %d want %d", got, oldSince)
	}
	if got := c.active.Load(); got != 1 {
		t.Fatalf("active=%d want 1（调用方取消不应切换镜像）", got)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, h := range seen {
		if h == hosts[1] {
			t.Fatalf("caller cancel must not fall back to backup, seen %v", seen)
		}
	}
}
