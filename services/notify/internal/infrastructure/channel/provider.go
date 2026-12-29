package channel

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"time"

	"github.com/hqpush/gate/packages/secretx"
)

const channelConfigTTL = 30 * time.Second

// ConfigProvider 基于 notify_channel 密文表的渠道配置热加载源（实现 MailLookup 与 SmsLookup）。
// 数据库查询在互斥锁外执行以避免阻塞并发读；当渠道被停用（enabled = FALSE）时自动清除对应缓存。
type ConfigProvider struct {
	db   *sql.DB
	ring *secretx.KeyRing
	ttl  time.Duration

	mu       sync.Mutex
	mail     MailConfig
	mailOK   bool
	sms      SmsConfig
	smsOK    bool
	loadedAt time.Time
}

// NewConfigProvider 创建渠道配置热加载器；db 或 ring 为 nil 时恒回退环境变量配置。
func NewConfigProvider(db *sql.DB, ring *secretx.KeyRing, ttl time.Duration) *ConfigProvider {
	if ttl <= 0 {
		ttl = channelConfigTTL
	}
	return &ConfigProvider{db: db, ring: ring, ttl: ttl}
}

// Mail 返回当前生效的数据库邮件配置；未启用或未配置时返回 false 以回退环境变量。
func (p *ConfigProvider) Mail(ctx context.Context) (MailConfig, bool) {
	p.ensure(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mail, p.mailOK
}

// SMS 返回当前生效的数据库短信配置；未启用或未配置时返回 false 以回退环境变量。
func (p *ConfigProvider) SMS(ctx context.Context) (SmsConfig, bool) {
	p.ensure(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sms, p.smsOK
}

// Reload 强制失效本地缓存，供管理端更新渠道配置后立即生效。
func (p *ConfigProvider) Reload() {
	p.mu.Lock()
	p.loadedAt = time.Time{}
	p.mu.Unlock()
}

func (p *ConfigProvider) ensure(ctx context.Context) {
	p.mu.Lock()
	if !p.loadedAt.IsZero() && time.Since(p.loadedAt) < p.ttl {
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()

	if p.db == nil || p.ring == nil {
		p.mu.Lock()
		p.loadedAt = time.Now()
		p.mu.Unlock()
		return
	}

	rows, err := p.db.QueryContext(ctx,
		`SELECT channel, config_enc FROM notify_channel WHERE enabled = TRUE ORDER BY id`)
	if err != nil {
		// 查询异常时保留上次成功快照，仅刷新时间戳避免瞬时重试风暴。
		p.mu.Lock()
		p.loadedAt = time.Now()
		p.mu.Unlock()
		return
	}
	defer rows.Close()

	var (
		nextMail   MailConfig
		nextMailOK bool
		nextSMS    SmsConfig
		nextSMSOK  bool
	)
	for rows.Next() {
		var ch, enc string
		if err := rows.Scan(&ch, &enc); err != nil {
			continue
		}
		plain, err := p.ring.Decrypt(enc)
		if err != nil {
			continue
		}
		switch ch {
		case "mail":
			if !nextMailOK {
				if c, err := mailConfigFromJSON(plain); err == nil {
					nextMail, nextMailOK = c, true
				}
			}
		case "sms":
			if !nextSMSOK {
				if c, err := smsConfigFromJSON(plain); err == nil {
					nextSMS, nextSMSOK = c, true
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		p.mu.Lock()
		p.loadedAt = time.Now()
		p.mu.Unlock()
		return
	}

	p.mu.Lock()
	p.mail, p.mailOK = nextMail, nextMailOK
	p.sms, p.smsOK = nextSMS, nextSMSOK
	p.loadedAt = time.Now()
	p.mu.Unlock()
}

type mailConfigJSON struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	TLSMode  string `json:"tls_mode"`
	Username string `json:"username"`
	Password string `json:"password"`
	Sender   string `json:"sender"`
}

type smsConfigJSON struct {
	Provider  string `json:"provider"`
	AccessKey string `json:"ak_id"`
	Secret    string `json:"ak_secret"`
	Sign      string `json:"sign"`
	Template  string `json:"template"`
	Endpoint  string `json:"endpoint"`
}

func mailConfigFromJSON(plain string) (MailConfig, error) {
	var j mailConfigJSON
	if err := json.Unmarshal([]byte(plain), &j); err != nil {
		return MailConfig{}, err
	}
	return MailConfig{
		Host: j.Host, Port: j.Port, TLSMode: j.TLSMode,
		Username: j.Username, Password: j.Password, Sender: j.Sender,
	}, nil
}

func smsConfigFromJSON(plain string) (SmsConfig, error) {
	var j smsConfigJSON
	if err := json.Unmarshal([]byte(plain), &j); err != nil {
		return SmsConfig{}, err
	}
	return SmsConfig{
		Provider: j.Provider, AccessKeyID: j.AccessKey, AccessKeySecret: j.Secret,
		SignName: j.Sign, TemplateCode: j.Template, Endpoint: j.Endpoint,
	}, nil
}
