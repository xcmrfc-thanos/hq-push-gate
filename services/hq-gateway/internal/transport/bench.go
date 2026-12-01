// 内部压测调压端点：POST /internal/bench/tick-source（X-Internal-Token 鉴权）。
package transport

import (
	"crypto/subtle"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/hqpush/gate/packages/httpx"
)

// SimController 可调压模拟源（sim 源实现；其他源为 nil）。
type SimController interface {
	UpdateRate(rate float64)
	Rate() float64
}

type benchReq struct {
	Rate float64 `json:"rate"`
}

func RegisterBench(r *gin.Engine, ctrl SimController, token string) {
	r.POST("/internal/bench/tick-source", func(c *gin.Context) {
		if subtle.ConstantTimeCompare([]byte(c.GetHeader("X-Internal-Token")), []byte(token)) != 1 {
			httpx.GinErr(c, http.StatusUnauthorized, 40103, "unauthorized")
			return
		}
		if ctrl == nil {
			httpx.GinErr(c, http.StatusConflict, 40901, "sim source not running")
			return
		}
		var req benchReq
		if err := c.ShouldBindJSON(&req); err != nil {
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
