package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/obs"
)

func TestEnvelopeHelpers(t *testing.T) {
	rec := httptest.NewRecorder()
	OK(rec, http.StatusOK, map[string]string{"k": "v"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"code":0`) {
		t.Fatalf("OK response=%d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	Err(rec, http.StatusBadRequest, 40001, "bad request")
	if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), `"data"`) {
		t.Fatalf("Err response=%d %s", rec.Code, rec.Body.String())
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/ok", func(c *gin.Context) { GinOK(c, http.StatusCreated, gin.H{"id": 1}) })
	r.GET("/err", func(c *gin.Context) { GinErr(c, http.StatusUnauthorized, 40103, "unauthorized") })

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ok", nil))
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"msg":"ok"`) {
		t.Fatalf("GinOK response=%d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/err", nil))
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"code":40103`) {
		t.Fatalf("GinErr response=%d %s", rec.Code, rec.Body.String())
	}
}

func TestNewGinEngineHealthzReadyzMetricsAndMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	metrics := obs.NewMetrics()
	readyErr := error(nil)
	r := NewGinEngine(metrics, func(ctx context.Context) error { return readyErr })
	r.GET("/panic", func(c *gin.Context) { panic("boom") })

	// /healthz + trace headers
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("/healthz=%d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get(obs.TraceparentHeader) == "" || rec.Header().Get("X-Trace-Id") != "" {
		t.Fatalf("expected W3C traceparent only, got %v", rec.Header())
	}

	// /readyz ok
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ready" {
		t.Fatalf("/readyz ok=%d %q", rec.Code, rec.Body.String())
	}

	// /readyz error -> 503
	readyErr = errors.New("db down")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != "not ready" {
		t.Fatalf("/readyz err=%d %q", rec.Code, rec.Body.String())
	}

	// /metrics present when metrics != nil
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "go_goroutines") {
		t.Fatalf("/metrics=%d len=%d", rec.Code, rec.Body.Len())
	}

	// Recovery middleware catches panics
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/panic", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("/panic status=%d, want 500", rec.Code)
	}

	// nil metrics omits /metrics; nil readyFn returns 200 ready
	rNoMetrics := NewGinEngine(nil, nil)
	rec = httptest.NewRecorder()
	rNoMetrics.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("nil metrics /metrics=%d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	rNoMetrics.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("nil readyFn /readyz=%d, want 200", rec.Code)
	}
}

func TestNewGinEngineReadyzTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	orig := readyTimeout
	readyTimeout = 30 * time.Millisecond
	t.Cleanup(func() { readyTimeout = orig })

	if orig != 2*time.Second {
		t.Fatalf("default readyTimeout=%v, want 2s", orig)
	}

	r := NewGinEngine(nil, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz timeout status=%d, want 503", rec.Code)
	}
}

func TestGinInternalAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("empty configured token always rejected", func(t *testing.T) {
		called := false
		r := gin.New()
		r.GET("/internal", GinInternalAuth(""), func(c *gin.Context) {
			called = true
			c.Status(http.StatusOK)
		})
		for _, hdr := range []string{"", "anything"} {
			req := httptest.NewRequest(http.MethodGet, "/internal", nil)
			if hdr != "" {
				req.Header.Set("X-Internal-Token", hdr)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("empty token with header %q: status=%d, want 401", hdr, rec.Code)
			}
			if called {
				t.Fatalf("handler must not run when configured token is empty")
			}
		}
	})

	t.Run("matching token allowed and wrong token rejected", func(t *testing.T) {
		r := gin.New()
		r.GET("/internal", GinInternalAuth("secret-tok"), func(c *gin.Context) {
			GinOK(c, http.StatusOK, gin.H{"ok": true})
		})

		// wrong token
		req := httptest.NewRequest(http.MethodGet, "/internal", nil)
		req.Header.Set("X-Internal-Token", "wrong-tok")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong token status=%d, want 401", rec.Code)
		}
		var env struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Code != 40103 {
			t.Fatalf("unexpected error envelope: %s (%v)", rec.Body.String(), err)
		}

		// correct token
		req = httptest.NewRequest(http.MethodGet, "/internal", nil)
		req.Header.Set("X-Internal-Token", "secret-tok")
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("valid token status=%d, want 200", rec.Code)
		}
	})
}

func TestMaxBodyMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/upload", MaxBodyMiddleware(8), func(c *gin.Context) {
		data, err := io.ReadAll(c.Request.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				GinErr(c, http.StatusRequestEntityTooLarge, 41301, "payload too large")
				return
			}
			GinErr(c, http.StatusBadRequest, 40001, err.Error())
			return
		}
		c.String(http.StatusOK, string(data))
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/upload", bytes.NewBufferString("12345678")))
	if rec.Code != http.StatusOK || rec.Body.String() != "12345678" {
		t.Fatalf("within limit=%d %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/upload", bytes.NewBufferString("123456789")))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over limit status=%d, want 413", rec.Code)
	}
}

func TestServeGraceful(t *testing.T) {
	srv := newHTTPServer(":0", http.NewServeMux())
	if srv.ReadHeaderTimeout != 5*time.Second {
		t.Fatalf("ReadHeaderTimeout=%v, want 5s", srv.ReadHeaderTimeout)
	}
	if shutdownTimeout != 10*time.Second {
		t.Fatalf("shutdownTimeout=%v, want 10s", shutdownTimeout)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()

	started := make(chan struct{})
	release := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("done"))
	})

	ctx, cancel := context.WithCancel(context.Background())
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- serveListenerGraceful(ctx, ln, newHTTPServer(addr, mux), nil)
	}()

	respCh := make(chan *http.Response, 1)
	reqErrCh := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + addr + "/slow")
		if err != nil {
			reqErrCh <- err
			return
		}
		respCh <- resp
	}()

	<-started
	cancel()

	// Shutdown should wait for the in-flight request before returning.
	select {
	case err := <-serveErr:
		t.Fatalf("ServeGraceful returned before in-flight request drained: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	close(release)

	select {
	case err := <-reqErrCh:
		t.Fatalf("client request failed: %v", err)
	case resp := <-respCh:
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%d, want 200", resp.StatusCode)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for response")
	}

	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("ServeGraceful error=%v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ServeGraceful to stop")
	}
}
