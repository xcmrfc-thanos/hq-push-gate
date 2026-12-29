// Package transport 提供 market-worker 管理 HTTP 路由（健康检查、就绪探针与 Prometheus 指标）。
package transport

import (
	"context"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
)

// NewRouter 创建 market-worker 管理 HTTP 路由引擎。
func NewRouter(metrics *obs.Metrics, readyFn func(context.Context) error) *gin.Engine {
	return httpx.NewGinEngine(metrics, readyFn)
}
