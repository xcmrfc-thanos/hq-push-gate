package transport

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
)

const benchMaxBodyBytes = 16 << 10

// SimController 定义可动态调压的模拟行情源控制接口（sim 源实现，其余源为 nil）。
type SimController interface {
	UpdateRate(rate float64)
	Rate() float64
}

type benchReq struct {
	Rate float64 `json:"rate"`
}

// RegisterBench 注册内部压测调压路由 POST /internal/bench/tick-source（含内部令牌鉴权与请求体上限）。
func RegisterBench(r *gin.Engine, ctrl SimController, token string) {
	group := r.Group("/internal/bench",
		httpx.GinInternalAuth(token),
		httpx.MaxBodyMiddleware(benchMaxBodyBytes),
	)
	group.POST("/tick-source", func(c *gin.Context) {
		if ctrl == nil {
			httpx.GinErr(c, http.StatusConflict, 40901, "sim source not running")
			return
		}
		var req benchReq
		if err := c.ShouldBindJSON(&req); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				httpx.GinErr(c, http.StatusRequestEntityTooLarge, 41301, "payload too large")
				return
			}
			httpx.GinErr(c, http.StatusBadRequest, 40020, "invalid json")
			return
		}
		if req.Rate < 0 || req.Rate > 1_000_000 {
			httpx.GinErr(c, http.StatusBadRequest, 40021, "rate out of range")
			return
		}
		ctrl.UpdateRate(req.Rate)
		httpx.GinOK(c, http.StatusOK, map[string]float64{"rate": ctrl.Rate()})
	})
}
