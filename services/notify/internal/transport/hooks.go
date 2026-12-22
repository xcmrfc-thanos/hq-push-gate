// 服务商回调入口（Gin 版）：EventBridge 邮件事件（投递回执/退订）。
package transport

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/repository"
)

// RuleBcastPublisher 向 rule_bcast 发规则撤销事件的接口（kafkax 适配）。
type RuleBcastPublisher interface {
	PublishRuleDelete(ctx context.Context, msg *hqv1.RuleMsg) error
}

// RegisterHooks 挂载 /internal/hooks/* 到 Gin 路由器。
func RegisterHooks(r *gin.Engine, store *repository.PGStore, bcast RuleBcastPublisher,
	internalToken, hookSecret string, log interface {
		Error(msg string, args ...any)
	}) {
	r.POST("/internal/hooks/dmail", func(c *gin.Context) {
		body, err := readBody(c)
		if err != nil {
			httpx.GinErr(c, http.StatusBadRequest, 40006, "read body failed")
			return
		}
		if !authHookBody(c, body, internalToken, hookSecret) {
			httpx.GinErr(c, http.StatusUnauthorized, 40102, "unauthorized")
			return
		}
		var evt struct {
			Type   string `json:"type"`
			Source string `json:"source"`
			Data   struct {
				ToAddress string `json:"toAddress"`
				Subject   string `json:"subject"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &evt); err != nil || evt.Type == "" {
			httpx.GinErr(c, http.StatusBadRequest, 40007, "invalid event body")
			return
		}

		switch evt.Type {
		case "dm:Feedback:Unsubscribe":
			res, err := store.UnsubscribeByEmail(c.Request.Context(), evt.Data.ToAddress)
			if err != nil {
				log.Error("unsubscribe by email failed", "err", err)
				httpx.GinErr(c, http.StatusServiceUnavailable, 50304, "unsubscribe failed")
				return
			}
			for _, r2 := range res.Rules {
				msg := hqv1.RuleMsg{
					RuleId:      r2.ID,
					Version:     r2.Version + 1,
					Op:          "DELETE",
					Market:      hqv1.Market(hqv1.Market_value[r2.Market]),
					Symbol:      r2.Symbol,
					Type:        hqv1.RuleType(hqv1.RuleType_value[r2.RuleType]),
					Condition:   r2.Condition,
					CooldownSec: int32(r2.CooldownSec),
				}
				if err := bcast.PublishRuleDelete(c.Request.Context(), &msg); err != nil {
					log.Error("publish rule delete failed", "rule_id", r2.ID, "err", err)
				}
			}
			log.Error("unsubscribe by email processed", "event", evt.Type,
				"email", obs.MaskEmail(evt.Data.ToAddress), "user", res.UserID, "rules_disabled", len(res.Rules))
		case "dm:Deliver:Succeed", "dm:Deliver:Fail":
			status := "SENT"
			if evt.Type == "dm:Deliver:Fail" {
				status = "FAIL"
			}
			if err := store.RecordDeliveryReceipt(c.Request.Context(), evt.Data.ToAddress, status); err != nil {
				log.Error("record receipt failed", "err", err)
			}
		}
		httpx.GinOK(c, http.StatusOK, gin.H{})
	})

	r.POST("/internal/hooks/sms", func(c *gin.Context) {
		body, err := readBody(c)
		if err != nil {
			httpx.GinErr(c, http.StatusBadRequest, 40006, "read body failed")
			return
		}
		if !authHookBody(c, body, internalToken, hookSecret) {
			httpx.GinErr(c, http.StatusUnauthorized, 40102, "unauthorized")
			return
		}
		httpx.GinOK(c, http.StatusOK, gin.H{})
	})
}

func authHookBody(c *gin.Context, body []byte, internalToken, hookSecret string) bool {
	if sig := c.GetHeader("X-Hook-Sign"); sig != "" && hookSecret != "" {
		mac := hmac.New(sha256.New, []byte(hookSecret))
		mac.Write(body)
		expected := hex.EncodeToString(mac.Sum(nil))
		return hmac.Equal([]byte(sig), []byte(expected))
	}
	return internalToken != "" && c.GetHeader("X-Internal-Token") == internalToken
}
