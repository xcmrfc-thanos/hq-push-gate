package transport

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
)

// UserDataStore 账号数据导出与注销清理持久化接口（参见 docs/ops/security/user-data.md）。
type UserDataStore interface {
	ExportUserData(ctx context.Context, userID string) (map[string]any, error)
	DeleteUserData(ctx context.Context, userID string) (map[string]int64, error)
}

// RegisterUserData 挂载 /internal/v1/users/:user_id/export 与 /internal/v1/users/:user_id/data 端点。
func RegisterUserData(r *gin.Engine, store UserDataStore, token string) {
	if store == nil {
		return
	}
	auth := httpx.GinInternalAuth(token)
	r.GET("/internal/v1/users/:user_id/export", auth, func(c *gin.Context) {
		uid := c.Param("user_id")
		if uid == "" {
			httpx.GinErr(c, http.StatusBadRequest, 40010, "user_id required")
			return
		}
		data, err := store.ExportUserData(c.Request.Context(), uid)
		if err != nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "export user data failed")
			return
		}
		httpx.GinOK(c, http.StatusOK, data)
	})
	r.DELETE("/internal/v1/users/:user_id/data", auth, func(c *gin.Context) {
		uid := c.Param("user_id")
		if uid == "" {
			httpx.GinErr(c, http.StatusBadRequest, 40010, "user_id required")
			return
		}
		deleted, err := store.DeleteUserData(c.Request.Context(), uid)
		if err != nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "delete user data failed")
			return
		}
		httpx.GinOK(c, http.StatusOK, map[string]any{"deleted": deleted})
	})
}
