// Package channel 提供 notify 外部通知渠道基础设施适配器与策略注册表
// （涵盖 webhook、feishu、dingtalk、wecom、mail、sms 及成本熔断/热加载能力）。
// 投递决策与装饰器管线位于 application 层，本包仅聚焦协议封装与出站安全校验
// （规范见 docs/architecture/05-security-and-api.md）。
package channel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

const maxResponseBodyBytes = 64 << 10 // 64 KiB 响应体读取上限，防止异常上游打爆内存

// OutboundMessage 渠道无关的规范化出站消息载荷。
type OutboundMessage struct {
	UserID        string         // 接收用户（UUIDv7）
	EventID       string         // 关联告警事件 ID
	RuleID        string         // 关联规则或雷达 ID（系统级消息可为空）
	EventType     string         // 事件类型（Webhook 默认 alarm_event）
	Subject       string         // 邮件主题
	Body          string         // 正文内容（纯文本、Markdown 或 JSON）
	Recipient     string         // 脱敏安全收件地址（邮箱/手机号/URL，仅用于发送或审计）
	IMTarget      *IMTarget      // 结构化 IM 群机器人目标
	WebhookTarget *WebhookTarget // 结构化 Webhook 回调目标
}

// ErrChannelUnavailable 渠道未配置或不可用错误，供上层决策器触发降级且跳过重试。
var ErrChannelUnavailable = errors.New("channel unavailable")

// ChannelSender 通知渠道统一发送策略接口；providerMsgID 用于服务商回执对账。
type ChannelSender interface {
	Send(ctx context.Context, msg OutboundMessage) (providerMsgID string, err error)
	Name() string
}

// NormalizeChannelName 将渠道名称归一化为注册表标准键（dd 统一映射为 dingtalk）。
func NormalizeChannelName(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "dd" {
		return "dingtalk"
	}
	return n
}

// SenderRegistry 通知渠道策略注册表，按规范渠道名并发安全地注册与解析 ChannelSender。
type SenderRegistry struct {
	mu      sync.RWMutex
	senders map[string]ChannelSender
}

// NewSenderRegistry 创建通知渠道策略注册表并批量注册初始策略。
func NewSenderRegistry(senders ...ChannelSender) *SenderRegistry {
	reg := &SenderRegistry{senders: make(map[string]ChannelSender, len(senders))}
	for _, s := range senders {
		if s != nil {
			reg.Register(s.Name(), s)
		}
	}
	return reg
}

// Register 注册指定渠道名的发送策略；相同规范名后注册覆盖前注册。
func (r *SenderRegistry) Register(name string, s ChannelSender) {
	if r == nil || s == nil {
		return
	}
	key := NormalizeChannelName(name)
	if key == "" {
		return
	}
	r.mu.Lock()
	r.senders[key] = s
	r.mu.Unlock()
}

// Get 按渠道名查询已注册发送策略（自动兼容 dd -> dingtalk 别名）。
func (r *SenderRegistry) Get(name string) (ChannelSender, bool) {
	if r == nil {
		return nil, false
	}
	key := NormalizeChannelName(name)
	r.mu.RLock()
	s, ok := r.senders[key]
	r.mu.RUnlock()
	return s, ok
}

// UnavailableSender 未配置通道的哨兵实现，始终返回 ErrChannelUnavailable。
type UnavailableSender struct {
	channel string
}

// NewUnavailableSender 构造指定渠道名的不可用占位策略。
func NewUnavailableSender(name string) ChannelSender {
	return UnavailableSender{channel: NormalizeChannelName(name)}
}

// Name 返回占位策略对应的渠道名。
func (u UnavailableSender) Name() string { return u.channel }

// Send 恒返回 ErrChannelUnavailable。
func (u UnavailableSender) Send(context.Context, OutboundMessage) (string, error) {
	return "", fmt.Errorf("%w: %s not configured", ErrChannelUnavailable, u.channel)
}
