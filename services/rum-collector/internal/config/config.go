// Package config 加载 rum-collector 配置（前缀 RUM_）。
package config

import "github.com/hqpush/gate/packages/configx"

// Config RUM 采集服务配置。
type Config struct {
	HTTPAddr       string   // 健康检查/指标/RUM 接入监听地址（默认 :23040）
	AllowedOrigins []string // 允许的浏览器 Origin；"*" 表示放行全部（生产建议显式域名列表）
	MaxBodyBytes   int64    // 单次上报请求体上限（默认 32KB，防滥用）
}

// Load 从环境变量加载配置：
//
//	RUM_HTTP_ADDR / RUM_ALLOWED_ORIGINS（逗号分隔，默认 *） / RUM_MAX_BODY_BYTES
func Load() Config {
	e := configx.New("RUM")
	origins := e.List("ALLOWED_ORIGINS", []string{"*"})
	if len(origins) == 0 {
		origins = []string{"*"}
	}
	return Config{
		HTTPAddr:       e.Str("HTTP_ADDR", ":23040"),
		AllowedOrigins: origins,
		MaxBodyBytes:   e.Int64("MAX_BODY_BYTES", 32*1024),
	}
}
