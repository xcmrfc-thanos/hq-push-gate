package transport

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/secretx"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

// ChannelAdminDeps 渠道配置管理端点依赖；DB 为 nil 时跳过路由注册。
type ChannelAdminDeps struct {
	DB    *sql.DB
	Ring  *secretx.KeyRing
	Prov  *channel.ConfigProvider
	Token string
}

// RegisterChannelAdmin 挂载 /internal/v1/channels* 渠道配置管理与连通性测试端点
// （安全与加密规范见 docs/architecture/05-security-and-api.md）。
func RegisterChannelAdmin(r *gin.Engine, d ChannelAdminDeps) {
	if d.DB == nil {
		return
	}
	v1 := r.Group("/internal/v1/channels", httpx.GinInternalAuth(d.Token), httpx.MaxBodyMiddleware(maxInternalBodyBytes))

	v1.GET("", func(c *gin.Context) {
		if d.Ring == nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50311, "master key not configured")
			return
		}
		rows, err := d.DB.QueryContext(c.Request.Context(),
			`SELECT id::text, channel, name, config_enc, enabled FROM notify_channel ORDER BY channel, id`)
		if err != nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "query failed")
			return
		}
		defer rows.Close()
		items := make([]map[string]any, 0, 4)
		for rows.Next() {
			var id, ch, name, enc string
			var enabled bool
			if err := rows.Scan(&id, &ch, &name, &enc, &enabled); err != nil {
				httpx.GinErr(c, http.StatusInternalServerError, 50011, "channel scan failed")
				return
			}
			plain, err := d.Ring.Decrypt(enc)
			if err != nil {
				httpx.GinErr(c, http.StatusInternalServerError, 50011, "channel config decrypt failed")
				return
			}
			var cfg map[string]any
			if err := json.Unmarshal([]byte(plain), &cfg); err != nil {
				httpx.GinErr(c, http.StatusInternalServerError, 50011, "channel config decode failed")
				return
			}
			for _, k := range []string{"password", "ak_secret", "token"} {
				if v, ok := cfg[k].(string); ok {
					cfg[k] = secretx.MaskSecret(v)
				}
			}
			items = append(items, map[string]any{
				"id": id, "channel": ch, "name": name, "enabled": enabled, "config": cfg,
			})
		}
		if err := rows.Err(); err != nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "query failed")
			return
		}
		httpx.GinOK(c, http.StatusOK, map[string]any{"items": items})
	})

	v1.PUT("/mail", func(c *gin.Context) {
		putChannelConfigGin(c, d, "mail", func(body map[string]any) (map[string]any, error) {
			cfg := map[string]any{
				"host": body["host"], "port": body["port"], "tls_mode": body["tls_mode"],
				"username": body["username"], "password": body["password"], "sender": body["sender"],
			}
			for _, k := range []string{"host", "username", "password", "sender"} {
				if s, _ := cfg[k].(string); strings.TrimSpace(s) == "" {
					return nil, errors.New("missing required fields")
				}
			}
			safeHost, err := validateSMTPHost(cfg["host"].(string))
			if err != nil {
				return nil, err
			}
			cfg["host"] = safeHost
			return cfg, nil
		})
	})

	v1.PUT("/sms", func(c *gin.Context) {
		putChannelConfigGin(c, d, "sms", func(body map[string]any) (map[string]any, error) {
			cfg := map[string]any{
				"provider": body["provider"], "ak_id": body["ak_id"], "ak_secret": body["ak_secret"],
				"sign": body["sign"], "template": body["template"], "endpoint": body["endpoint"],
			}
			for _, k := range []string{"ak_id", "ak_secret", "sign", "template"} {
				if s, _ := cfg[k].(string); strings.TrimSpace(s) == "" {
					return nil, errors.New("missing required fields")
				}
			}
			if rawEndpoint, ok := cfg["endpoint"].(string); ok && strings.TrimSpace(rawEndpoint) != "" {
				safe, err := secretx.ValidateBaseURL(rawEndpoint)
				if err != nil {
					return nil, err
				}
				cfg["endpoint"] = safe
			}
			return cfg, nil
		})
	})

	v1.POST("/mail/test", func(c *gin.Context) {
		var req struct {
			To string `json:"to"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.To == "" {
			httpx.GinErr(c, http.StatusBadRequest, 40010, "to required")
			return
		}
		cfg, ok := d.Prov.Mail(c.Request.Context())
		if !ok {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50311, "mail channel not configured")
			return
		}
		_, err := channel.NewMailSender(cfg).Send(c.Request.Context(), channel.OutboundMessage{
			Recipient: req.To,
			Subject:   "【行情告警】渠道配置测试邮件",
			Body:      "notify 渠道配置连通性测试邮件。",
		})
		if err != nil {
			httpx.GinErr(c, http.StatusBadGateway, 50312, "send failed: "+err.Error())
			return
		}
		httpx.GinOK(c, http.StatusOK, map[string]bool{"sent": true})
	})
}

func validateSMTPHost(raw string) (string, error) {
	host := strings.TrimSpace(raw)
	if host == "" || strings.ContainsAny(host, "/\\@?# \t\r\n") {
		return "", errors.New("invalid smtp host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !secretx.IsPublicIP(ip) {
			return "", errors.New("smtp host private or reserved address rejected")
		}
		return host, nil
	}
	if strings.Contains(host, ":") {
		return "", errors.New("invalid smtp host")
	}
	if _, err := secretx.ValidateBaseURL("https://" + host); err != nil {
		return "", err
	}
	return host, nil
}

func putChannelConfigGin(c *gin.Context, d ChannelAdminDeps, ch string,
	validate func(map[string]any) (map[string]any, error)) {
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		httpx.GinErr(c, http.StatusBadRequest, 40010, "invalid json")
		return
	}
	cfg, err := validate(body)
	if err != nil {
		httpx.GinErr(c, http.StatusBadRequest, 40010, err.Error())
		return
	}
	plain, _ := json.Marshal(cfg)
	enc, err := d.Ring.Encrypt(string(plain))
	if err != nil {
		httpx.GinErr(c, http.StatusServiceUnavailable, 50311, "master key not configured")
		return
	}
	name, _ := body["name"].(string)
	if name == "" {
		name = "default"
	}
	enabled := true
	if v, ok := body["enabled"].(bool); ok {
		enabled = v
	}
	var id string
	if err := d.DB.QueryRowContext(c.Request.Context(),
		`INSERT INTO notify_channel (channel, name, config_enc, enabled)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (channel, name) DO UPDATE
		 SET config_enc = EXCLUDED.config_enc, enabled = EXCLUDED.enabled
		 RETURNING id::text`,
		ch, name, enc, enabled).Scan(&id); err != nil {
		httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "upsert failed")
		return
	}
	if d.Prov != nil {
		d.Prov.Reload()
	}
	httpx.GinOK(c, http.StatusOK, map[string]any{"id": id, "channel": ch, "name": name})
}
