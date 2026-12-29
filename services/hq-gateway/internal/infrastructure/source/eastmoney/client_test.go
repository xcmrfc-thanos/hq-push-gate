package eastmoney

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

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
		"600000": "1.600000",
		"688981": "1.688981",
		"000001": "0.000001",
		"300750": "0.300750",
		"830799": "0.830799",
		"AAPL":   "",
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

func TestSnapshotParseAndUserAgent(t *testing.T) {
	var gotPath, gotQuery, gotUA string
	c := newClientWith(rtFunc(func(r *http.Request) (*http.Response, error) {
		gotPath, gotQuery, gotUA = r.URL.Path, r.URL.RawQuery, r.Header.Get("User-Agent")
		return respJSON(snapshotOK)
	}))

	ticks, skipped, err := c.Snapshot(context.Background(), []string{"600000", "000001", "300750", "BAD"})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if gotUA != "hq-push-gate/1.0" {
		t.Errorf("User-Agent=%q want %q", gotUA, "hq-push-gate/1.0")
	}
	if gotPath != pathQuote {
		t.Errorf("path=%q want %q", gotPath, pathQuote)
	}
	for _, key := range []string{"fltt=2", "np=1", "secids=1.600000%2C0.000001%2C0.300750"} {
		if !strings.Contains(gotQuery, key) {
			t.Errorf("query missing %q: %s", key, gotQuery)
		}
	}
	if len(ticks) != 2 || skipped != 1 {
		t.Fatalf("ticks=%d skipped=%d want 2/1", len(ticks), skipped)
	}

	sh := ticks[0]
	if sh.Symbol != "600000" || sh.Exchange != "SSE" || sh.Market != 0 {
		t.Errorf("sh tick = %+v", sh)
	}
	if sh.LastPrice != 12.34 || sh.PreClose != 12.0 || sh.Open != 12.2 {
		t.Errorf("sh prices = %+v", sh)
	}
	if sh.Volume != 1234500 || sh.TimestampMS != 1725000000000 {
		t.Errorf("sh volume/ts = %v/%v", sh.Volume, sh.TimestampMS)
	}
	sz := ticks[1]
	if sz.Symbol != "300750" || sz.Exchange != "SZSE" {
		t.Errorf("sz tick = %+v", sz)
	}
}

func TestSnapshotAllowsOnlyWhitelistHost(t *testing.T) {
	c := newClientWith(rtFunc(func(*http.Request) (*http.Response, error) {
		t.Error("unexpected network request")
		return nil, errors.New("unreachable")
	}))
	if _, err := c.do(context.Background(), "evil.example.com", pathQuote, "a=1"); err == nil {
		t.Fatal("non-whitelist host should error")
	}
}

func TestSnapshotHTTPError(t *testing.T) {
	c := newClientWith(rtFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusTooManyRequests, Body: io.NopCloser(strings.NewReader(""))}, nil
	}))
	if _, _, err := c.Snapshot(context.Background(), []string{"600000"}); err == nil {
		t.Fatal("429 should return error")
	}
}

func TestSnapshotInvalidCode(t *testing.T) {
	for _, sym := range []string{"BAD", ""} {
		if _, _, err := newClientWith(nil).Snapshot(context.Background(), []string{sym}); err == nil {
			t.Errorf("invalid symbol %q should error", sym)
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
		t.Error("invalid value should error")
	}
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

func TestSnapshotHTTP5xxAnd429AndMalformedJSON(t *testing.T) {
	t.Run("5xx on all mirrors", func(t *testing.T) {
		for _, code := range []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable} {
			hits := 0
			c := newClientWith(rtFunc(func(*http.Request) (*http.Response, error) {
				hits++
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("upstream error"))}, nil
			}))
			_, _, err := c.Snapshot(context.Background(), []string{"600000"})
			if err == nil || !strings.Contains(err.Error(), "unexpected status") {
				t.Fatalf("status %d: err=%v, want unexpected status error", code, err)
			}
			if hits != len(hosts) {
				t.Fatalf("status %d: hits=%d, want %d mirrors tried", code, hits, len(hosts))
			}
		}
	})

	t.Run("429 rate limit", func(t *testing.T) {
		c := newClientWith(rtFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Retry-After": []string{"5"}},
				Body:       io.NopCloser(strings.NewReader("rate limited")),
			}, nil
		}))
		_, _, err := c.Snapshot(context.Background(), []string{"600000"})
		if err == nil || !strings.Contains(err.Error(), "429") {
			t.Fatalf("429 err=%v, want 429 error", err)
		}
	})

	t.Run("malformed json payloads", func(t *testing.T) {
		payloads := []struct {
			name string
			body string
		}{
			{"truncated json", `{"rc":0,"data":{"diff":[{"f12":"600000"`},
			{"html error page", `<html><body>502 Bad Gateway</body></html>`},
			{"invalid numeric field", `{"data":{"diff":[{"f12":"600000","f13":1,"f2":"NaN_bad","f18":12.0,"f124":1725000000}]}}`},
			{"null data", `{"rc":0,"data":null}`},
		}
		for _, tc := range payloads {
			c := newClientWith(rtFunc(func(*http.Request) (*http.Response, error) {
				return respJSON(tc.body)
			}))
			if _, _, err := c.Snapshot(context.Background(), []string{"600000"}); err == nil {
				t.Fatalf("%s: expected error for malformed payload %q", tc.name, tc.body)
			}
		}
	})
}

func TestPollerProbeDoesNotIngest(t *testing.T) {
	ingest := newFakeIngest(1)
	failMode := true
	c := newClientWith(rtFunc(func(*http.Request) (*http.Response, error) {
		if failMode {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return respJSON(snapshotOK)
	}))
	p := NewPoller(c, ingest, nil, []string{"600000"}, time.Second, 0, time.Second, time.Second, 80, false)
	if err := p.Probe(context.Background()); err == nil {
		t.Fatal("expected probe error on 503")
	}
	failMode = false
	if err := p.Probe(context.Background()); err != nil {
		t.Fatalf("expected probe ok after recovery, got %v", err)
	}
	if ingest.total() != 0 {
		t.Fatalf("Probe must not emit ticks into ingest, got %d", ingest.total())
	}
}
