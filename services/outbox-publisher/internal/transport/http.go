// Package transport 提供 outbox-publisher 的健康检查与指标 HTTP 引擎。
package transport

import (
	"context"
	"fmt"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
)

// Pinger 抽象数据库存活探针。
type Pinger interface {
	Ping(ctx context.Context) error
}

// NewEngine 构建标准运维 HTTP 引擎（/healthz、/readyz、/metrics），
// /readyz 在 2s 超时内校验数据库连通性与所有核心熔断器未处于 Open 状态。
func NewEngine(metrics *obs.Metrics, pinger Pinger, breakers ...*resilience.Breaker) *gin.Engine {
	return httpx.NewGinEngine(metrics, func(ctx context.Context) error {
		if pinger != nil {
			if err := pinger.Ping(ctx); err != nil {
				return fmt.Errorf("postgres ping failed: %w", err)
			}
		}
		for _, b := range breakers {
			if b != nil && b.State() == resilience.StateOpen {
				return fmt.Errorf("breaker %s open", b.Name())
			}
		}
		return nil
	})
}
