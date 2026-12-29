// Package httpx 提供统一 HTTP 响应信封、Gin 引擎基线、内部鉴权、请求体限流与优雅停机原语
// （规范见 docs/architecture/05-security-and-api.md）。
// 信封格式：成功 {code:0, msg:"ok", data}；失败 {code, msg}（data 省略），HTTP 状态码与业务码分段对齐。
package httpx

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/hqpush/gate/packages/obs"
)

var (
	readyTimeout    = 2 * time.Second
	shutdownTimeout = 10 * time.Second
)

// OK 成功信封：code=0，data 必须存在（无内容传空 struct{} / []）。
func OK(w http.ResponseWriter, status int, data any) {
	WriteJSON(w, status, map[string]any{"code": 0, "msg": "ok", "data": data})
}

// Err 失败信封：data 省略，status 为 HTTP 状态码（与 code 分段对齐）。
func Err(w http.ResponseWriter, status, code int, msg string) {
	WriteJSON(w, status, map[string]any{"code": code, "msg": msg})
}

// WriteJSON 通用 JSON 写出。
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// GinOK Gin 版成功信封。
func GinOK(c *gin.Context, status int, data any) {
	c.JSON(status, gin.H{"code": 0, "msg": "ok", "data": data})
}

// GinErr Gin 版失败信封。
func GinErr(c *gin.Context, status, code int, msg string) {
	c.JSON(status, gin.H{"code": code, "msg": msg})
}

// NewGinEngine 创建标准服务 Gin 引擎：非测试模式自动切换 ReleaseMode，挂载 Recovery 与链路追踪中间件，
// 并注册 /healthz、/readyz（调用 readyFn 时附带 2s 超时）以及可选的 /metrics 端点。
func NewGinEngine(metrics *obs.Metrics, readyFn func(context.Context) error) *gin.Engine {
	if gin.Mode() != gin.TestMode {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(obs.TraceGinMiddleware())
	r.GET("/healthz", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})
	r.GET("/readyz", func(c *gin.Context) {
		if readyFn != nil {
			ctx, cancel := context.WithTimeout(c.Request.Context(), readyTimeout)
			defer cancel()
			if err := readyFn(ctx); err != nil {
				c.String(http.StatusServiceUnavailable, "not ready")
				return
			}
		}
		c.String(http.StatusOK, "ready")
	})
	if metrics != nil && metrics.Registry != nil {
		r.GET("/metrics", gin.WrapH(promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{})))
	}
	return r
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
}

// ServeGraceful 启动带 5s ReadHeaderTimeout 的 HTTP 服务；当 ctx 取消时执行最长 10s 的优雅停机。
func ServeGraceful(ctx context.Context, addr string, handler http.Handler, log *slog.Logger) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return serveListenerGraceful(ctx, ln, newHTTPServer(addr, handler), log)
}

func serveListenerGraceful(ctx context.Context, ln net.Listener, srv *http.Server, log *slog.Logger) error {
	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		if log != nil {
			log.Info("http server shutting down", "addr", ln.Addr().String())
		}
		shutCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		shutErr := srv.Shutdown(shutCtx)
		serveErr := <-errCh
		if shutErr != nil {
			return shutErr
		}
		return serveErr
	}
}

// GinInternalAuth 内部接口鉴权中间件：以恒时比较校验 X-Internal-Token；
// 当配置令牌为空时一律返回 401 拒绝，防止空请求头绕过鉴权。
func GinInternalAuth(token string) gin.HandlerFunc {
	return func(c *gin.Context) {
		got := c.GetHeader("X-Internal-Token")
		if token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			GinErr(c, http.StatusUnauthorized, 40103, "unauthorized")
			c.Abort()
			return
		}
		c.Next()
	}
}

// MaxBodyMiddleware 请求体大小限制中间件：使用 http.MaxBytesReader 包装 c.Request.Body。
func MaxBodyMiddleware(limit int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if limit > 0 && c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		}
		c.Next()
	}
}
