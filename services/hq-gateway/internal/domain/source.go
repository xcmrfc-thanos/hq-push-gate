package domain

import "context"

// MarketSource 定义主动拉取型行情源领域端口接口。
// Run 阻塞直至 ctx 取消（正常返回 nil）或发生不可自行恢复的错误。
type MarketSource interface {
	Name() string
	Run(ctx context.Context) error
}

// Prober 定义可选的行情源探活接口；FailoverSource 在主源恢复探测时优先调用，
// 避免在备源正常运行期间向接入链路重复推送行情。
type Prober interface {
	Probe(ctx context.Context) error
}
