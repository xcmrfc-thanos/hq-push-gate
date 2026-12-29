package channel

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

const (
	mailRiskFooter = "\n\n---\n风险提示：股市有风险，投资需谨慎。本邮件由系统自动发送，不构成投资建议。\n" +
		"如需退订，请在邮件内点击“取消订阅”，或将本邮件地址加入过滤。"
	maxSubjectLen = 100
)

// MailConfig 通用 SMTP 邮件通道配置（支持 ssl 隐式 TLS / starttls / plain）。
type MailConfig struct {
	Host     string
	Port     int
	TLSMode  string
	Username string
	Password string
	Sender   string
}

func (c MailConfig) tlsMode() string {
	if c.TLSMode == "" {
		return "ssl"
	}
	return c.TLSMode
}

func (c MailConfig) configured() bool {
	return c.Host != "" && c.Port > 0 && c.Username != "" && c.Password != "" && c.Sender != ""
}

// MailLookup 邮件配置热加载接口；返回 false 时由调用方回退静态配置。
type MailLookup interface {
	Mail(ctx context.Context) (MailConfig, bool)
}

// MailSender SMTP 邮件发送策略；优先从 ConfigProvider 热取配置，缺失时回退静态配置。
type MailSender struct {
	prov     MailLookup
	fallback MailConfig
}

// NewMailSender 使用静态配置创建 SMTP 邮件发送策略。
func NewMailSender(cfg MailConfig) *MailSender { return &MailSender{fallback: cfg} }

// NewDynamicMailSender 创建支持 DB 密文配置热加载与环境变量兜底的邮件发送策略。
func NewDynamicMailSender(prov MailLookup, fallback MailConfig) *MailSender {
	return &MailSender{prov: prov, fallback: fallback}
}

// Name 返回渠道名 mail。
func (s *MailSender) Name() string { return "mail" }

// Send 通过 SMTP 发送告警邮件，正文自动附加合规风险提示与退订说明
// （参见 docs/ops/security/compliance-privacy.md）。
func (s *MailSender) Send(ctx context.Context, msg OutboundMessage) (string, error) {
	cfg := s.fallback
	if s.prov != nil {
		if c, ok := s.prov.Mail(ctx); ok {
			cfg = c
		}
	}
	if !cfg.configured() {
		return "", ErrChannelUnavailable
	}
	if msg.Recipient == "" {
		return "", fmt.Errorf("mail recipient empty")
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	subject := msg.Subject
	if len([]rune(subject)) > maxSubjectLen {
		subject = string([]rune(subject)[:maxSubjectLen]) + "..."
	}
	body := strings.TrimRight(msg.Body, "\n") + mailRiskFooter

	header := map[string]string{
		"From":         cfg.Sender,
		"To":           msg.Recipient,
		"Subject":      "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(subject)) + "?=",
		"MIME-Version": "1.0",
		"Content-Type": `text/plain; charset="UTF-8"`,
	}
	var sb strings.Builder
	for _, k := range []string{"From", "To", "Subject", "MIME-Version", "Content-Type"} {
		sb.WriteString(k + ": " + sanitizeHeader(header[k]) + "\r\n")
	}
	sb.WriteString("\r\n" + body)

	auth := smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
	dialNet := &net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	var err error
	switch cfg.tlsMode() {
	case "starttls", "plain":
		conn, err = dialNet.DialContext(ctx, "tcp", addr)
	default:
		dialer := &tls.Dialer{NetDialer: dialNet, Config: &tls.Config{ServerName: cfg.Host}}
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return "", fmt.Errorf("smtp dial: %w", err)
	}
	defer conn.Close()
	deadline := time.Now().Add(10 * time.Second)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)
	cli, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return "", fmt.Errorf("smtp client: %w", err)
	}
	defer cli.Close()
	if cfg.tlsMode() == "starttls" {
		if err = cli.StartTLS(&tls.Config{ServerName: cfg.Host}); err != nil {
			return "", fmt.Errorf("smtp starttls: %w", err)
		}
	}
	if err = cli.Auth(auth); err != nil {
		return "", fmt.Errorf("smtp auth: %w", err)
	}
	if err = cli.Mail(cfg.Username); err != nil {
		return "", fmt.Errorf("smtp mail from: %w", err)
	}
	if err = cli.Rcpt(msg.Recipient); err != nil {
		return "", fmt.Errorf("smtp rcpt: %w", err)
	}
	w, err := cli.Data()
	if err != nil {
		return "", fmt.Errorf("smtp data: %w", err)
	}
	if _, err = w.Write([]byte(sb.String())); err != nil {
		return "", fmt.Errorf("smtp write: %w", err)
	}
	if err = w.Close(); err != nil {
		return "", fmt.Errorf("smtp data close: %w", err)
	}
	if err = cli.Quit(); err != nil {
		return "", fmt.Errorf("smtp quit: %w", err)
	}
	return "smtp:" + msg.Recipient, nil
}

func sanitizeHeader(v string) string {
	v = strings.ReplaceAll(v, "\r", "")
	return strings.ReplaceAll(v, "\n", "")
}
