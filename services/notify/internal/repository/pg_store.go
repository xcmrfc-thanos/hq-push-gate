// Package repository 基础设施适配器：PostgreSQL alert-inbox、Redis 路由索引。
package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/packages/secretx"
	"github.com/hqpush/gate/services/notify/internal/application"
	"github.com/hqpush/gate/services/notify/internal/domain"
)

// PGStore alert-inbox 持久化（PostgreSQL 18）。ring 可选：配置后 DeveloperByUser /
// WebhookEndpointsByUser / VipByID 自动解密 v1: 密文（历史明文值原样兼容）。
type PGStore struct {
	db      *sql.DB
	ring    *secretx.KeyRing
	breaker *resilience.Breaker
}

// WithBreaker 注入 PostgreSQL 调用熔断/超时保护（docs/13 §三）。
func (s *PGStore) WithBreaker(b *resilience.Breaker) *PGStore {
	s.breaker = b
	return s
}

func (s *PGStore) do(ctx context.Context, fn func(context.Context) error) error {
	if s.breaker == nil {
		return fn(ctx)
	}
	return s.breaker.Do(ctx, fn)
}

// SetRing 注入主密钥环（app_secret / user_vip webhook 密文解密；在 secretx.LoadKeys 成功后调用）。
// 未注入时历史明文仍可读；遇到 v1: 密文则 fail-closed 返回明确错误，绝不把密文当 URL 使用。
func (s *PGStore) SetRing(r *secretx.KeyRing) { s.ring = r }

func NewPGStore(dsn string) (*PGStore, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)
	return &PGStore{db: db}, nil
}

func (s *PGStore) Close() error { return s.db.Close() }

func (s *PGStore) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// Rule alert_rule 行。
type Rule struct {
	ID              string
	UserID          string
	Market          string
	Symbol          string
	Status          int
	Version         int64
	ChannelPrefer   string // sms|email|""（""=继承 user_vip，docs/10 §3.3）
	RuleType        string // PRICE_ABOVE/...（rule_bcast DELETE 重建需要）
	Condition       string // JSON 条件
	CooldownSec     int64
	EndpointIDsJSON string // alert_rule.endpoint_ids_json 文本形式（空串=未绑定）
	Once            bool   // condition JSON once=true（W3-A1 once 闭环）
}

// RuleByID 查询规则（无论启停，只要存在即可投递；规则删除后触发的事件仍投递其归属用户）。
func (s *PGStore) RuleByID(ctx context.Context, id string) (*Rule, error) {
	const q = `SELECT id::text, user_id::text, market, symbol, status, version, COALESCE(channel_prefer, ''),
	                  COALESCE(endpoint_ids_json::text, ''), COALESCE("condition"::text, '')
	           FROM alert_rule WHERE id = $1`
	r := &Rule{}
	err := s.do(ctx, func(cctx context.Context) error {
		err := s.db.QueryRowContext(cctx, q, id).
			Scan(&r.ID, &r.UserID, &r.Market, &r.Symbol, &r.Status, &r.Version, &r.ChannelPrefer,
				&r.EndpointIDsJSON, &r.Condition)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if r.ID == "" {
		return nil, nil
	}
	r.Once = conditionOnce(r.Condition)
	return r, nil
}

// conditionOnce 解析 canonical condition JSON 的 once 标记（畸形 JSON 视为 false）。
func conditionOnce(condition string) bool {
	if strings.TrimSpace(condition) == "" {
		return false
	}
	var v struct {
		Once bool `json:"once"`
	}
	if err := json.Unmarshal([]byte(condition), &v); err != nil {
		return false
	}
	return v.Once
}

// DisableOnceRule once=true 规则首次触发后事务内停用并推进版本，同时写标准 RULE_DELETE
// outbox 事件（契约 K2 全量字段 + event_key=rule:{id}:v{newVersion}），供 Flink 撤销规则状态。
func (s *PGStore) DisableOnceRule(ctx context.Context, id string) error {
	return s.do(ctx, func(cctx context.Context) error {
		tx, err := s.db.BeginTx(cctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if err := s.disableOnceRuleTx(cctx, tx, id); err != nil {
			return err
		}
		return tx.Commit()
	})
}

// disableOnceRuleTx 在既有事务内停用 once 规则并写 RULE_DELETE outbox 事件（已停用为幂等 no-op）。
func (s *PGStore) disableOnceRuleTx(ctx context.Context, tx *sql.Tx, id string) error {
	var ruleID, userID, market, symbol, ruleType, condition string
	var cooldownSec, newVersion int64
	err := tx.QueryRowContext(ctx,
		`UPDATE alert_rule SET status = 0, version = version + 1
		 WHERE id = $1 AND status = 1
		 RETURNING id::text, user_id::text, market, symbol,
		           COALESCE(rule_type, ''), COALESCE("condition"::text, ''),
		           COALESCE(cooldown_sec, 60), version`,
		id).Scan(&ruleID, &userID, &market, &symbol, &ruleType, &condition,
		&cooldownSec, &newVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // 已停用/不存在：幂等 no-op
	}
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"ruleId":      ruleID,
		"version":     newVersion,
		"op":          "DELETE",
		"market":      market,
		"symbol":      symbol,
		"ruleType":    ruleType,
		"condition":   condition,
		"cooldownSec": cooldownSec,
	})
	if err != nil {
		return err
	}
	eventKey := fmt.Sprintf("rule:%s:v%d", ruleID, newVersion)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO outbox_event
		 (aggregate_type, aggregate_id, event_type, event_key, payload, status, retry_count, next_retry_at)
		 VALUES ('RULE', $1, 'RULE_DELETE', $2, CAST($3 AS jsonb), 'PENDING', 0, NOW())
		 ON CONFLICT (event_key) DO NOTHING`,
		ruleID, eventKey, string(payload)); err != nil {
		return err
	}
	return nil
}

// alertStore 适配方法（与 adapters.go 同包，按 owned 文件约束补充在 pg_store.go）：
// RuleOnce 复用 RuleByID 的 condition once 判定；DisableOnceRule 委托 PGStore 事务回写。
func (a *alertStore) RuleOnce(ctx context.Context, id string) (bool, error) {
	r, err := a.m.RuleByID(ctx, id)
	if err != nil || r == nil {
		return false, err
	}
	return r.Once, nil
}

func (a *alertStore) DisableOnceRule(ctx context.Context, id string) error {
	return a.m.DisableOnceRule(ctx, id)
}

// WebhookEndpointsByUser 查询用户已启用的多端点（user_webhook_endpoint WHERE enabled = 1）。
// secret 为 v1: 密文时在服务端解密；未配置主密钥环或解密失败时记错并跳过该端点，
// 绝不带着空密钥继续投递（避免签名绕过/静默失效）。
func (s *PGStore) WebhookEndpointsByUser(ctx context.Context, userID string) ([]*application.WebhookEndpointRow, error) {
	var out []*application.WebhookEndpointRow
	err := s.do(ctx, func(cctx context.Context) error {
		rows, err := s.db.QueryContext(cctx,
			`SELECT id::text, user_id::text, name, endpoint_type, url, COALESCE(secret, ''),
			        COALESCE(template_body, ''), trading_hours_only,
			        COALESCE(quiet_hours_json, ''), COALESCE(batch_window_sec, 0),
			        COALESCE(health_status, 'healthy'), COALESCE(consecutive_failures, 0),
			        last_error_at
			 FROM user_webhook_endpoint WHERE user_id = $1 AND enabled = 1 ORDER BY id ASC`, userID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			ep := &application.WebhookEndpointRow{}
			var lastErrAt sql.NullTime
			if err := rows.Scan(&ep.ID, &ep.UserID, &ep.Name, &ep.EndpointType, &ep.URL,
				&ep.Secret, &ep.TemplateBody, &ep.TradingHoursOnly,
				&ep.QuietHoursJSON, &ep.BatchWindowSec, &ep.HealthStatus, &ep.ConsecutiveFailures,
				&lastErrAt); err != nil {
				return err
			}
			if lastErrAt.Valid {
				ep.LastErrorAt = lastErrAt.Time
			}
			if ep.Secret != "" && strings.HasPrefix(ep.Secret, secretx.Prefix+":") {
				if s.ring == nil {
					slog.Error("skip webhook endpoint: secret encrypted but master keys not configured",
						"endpoint_id", ep.ID, "user_id", userID)
					continue
				}
				plain, derr := s.ring.Decrypt(ep.Secret)
				if derr != nil {
					slog.Error("skip webhook endpoint: secret decrypt failed",
						"endpoint_id", ep.ID, "user_id", userID, "err", derr)
					continue
				}
				ep.Secret = plain
			}
			out = append(out, ep)
		}
		return rows.Err()
	})
	return out, err
}

// RecordEndpointSuccess 外部端点投递成功：清零连续失败并置 healthy（端点健康度自愈）。
func (s *PGStore) RecordEndpointSuccess(ctx context.Context, endpointID string) error {
	if strings.TrimSpace(endpointID) == "" {
		return nil
	}
	return s.do(ctx, func(cctx context.Context) error {
		_, err := s.db.ExecContext(cctx,
			`UPDATE user_webhook_endpoint
			 SET consecutive_failures = 0, health_status = 'healthy'
			 WHERE id = $1`, endpointID)
		return err
	})
}

// RecordEndpointFailure 外部端点投递失败：累计连续失败次数；达阈值时置 degraded 并记录 last_error_at=NOW()。
func (s *PGStore) RecordEndpointFailure(ctx context.Context, endpointID string, consecutive int, degraded bool) error {
	if strings.TrimSpace(endpointID) == "" {
		return nil
	}
	if consecutive < 1 {
		consecutive = 1
	}
	return s.do(ctx, func(cctx context.Context) error {
		if degraded {
			_, err := s.db.ExecContext(cctx,
				`UPDATE user_webhook_endpoint
				 SET consecutive_failures = $2, health_status = 'degraded', last_error_at = NOW()
				 WHERE id = $1`, endpointID, consecutive)
			return err
		}
		_, err := s.db.ExecContext(cctx,
			`UPDATE user_webhook_endpoint
			 SET consecutive_failures = $2
			 WHERE id = $1`, endpointID, consecutive)
		return err
	})
}

// InsertAlertRecords 幂等批量落库：delivery_id 唯一键 + ON CONFLICT DO NOTHING；
// cursor_id 由 alert_cursor_seq 单调分配（行锁保证全局单调，即补拉游标）。
// 返回实际新插入的条数。
func (s *PGStore) InsertAlertRecords(ctx context.Context, records []*domain.AlertRecord) (int64, error) {
	if len(records) == 0 {
		return 0, nil
	}
	var n int64
	err := s.do(ctx, func(cctx context.Context) error {
		var err error
		n, err = s.insertAlertRecords(cctx, records)
		return err
	})
	return n, err
}

func (s *PGStore) insertAlertRecords(ctx context.Context, records []*domain.AlertRecord) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	inserted, err := s.insertAlertRecordsTx(ctx, tx, records)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return inserted, nil
}

// insertAlertRecordsTx 在既有事务内幂等落库 alert_record，返回实际新插入条数。
func (s *PGStore) insertAlertRecordsTx(ctx context.Context, tx *sql.Tx, records []*domain.AlertRecord) (int64, error) {
	// 使用 V4 原生序列按行分配单调 cursor_id（不再 UPDATE alert_cursor_seq 单行热点锁）；
	// 冲突跳过的 delivery_id 留下游标空洞无害（Pull 按 cursor_id > cursor 读取）。
	inserted := int64(0)
	for _, rec := range records {
		var cursorID int64
		if err := tx.QueryRowContext(ctx,
			`SELECT nextval('alert_record_cursor_seq')`).Scan(&cursorID); err != nil {
			return 0, fmt.Errorf("alloc cursor: %w", err)
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO alert_record
			 (delivery_id, event_id, rule_id, user_id, market, symbol, title, trigger_at, status, cursor_id)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			 ON CONFLICT (delivery_id) DO NOTHING`,
			rec.DeliveryID, rec.EventID, rec.RuleID, rec.UserID, rec.Market, rec.Symbol,
			rec.Title, rec.TriggerAt, domain.StatusPending, cursorID)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		inserted += n
		if n > 0 {
			rec.CursorID = cursorID
			rec.Status = domain.StatusPending
		}
	}
	return inserted, nil
}

// InsertAlertRecordsAndDisableOnce 在同一事务内幂等落库并停用 once 规则（+版本/RULE_DELETE outbox）。
// 任一失败整体回滚，重试时仍能重新插入并触发外发通知，避免"已插入但 once 停用失败"后 inserted==0 丢失通知。
func (s *PGStore) InsertAlertRecordsAndDisableOnce(ctx context.Context, records []*domain.AlertRecord, ruleID string) (int64, error) {
	if len(records) == 0 {
		return 0, nil
	}
	var inserted int64
	err := s.do(ctx, func(cctx context.Context) error {
		tx, err := s.db.BeginTx(cctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		inserted, err = s.insertAlertRecordsTx(cctx, tx, records)
		if err != nil {
			return err
		}
		if inserted > 0 && ruleID != "" {
			if err := s.disableOnceRuleTx(cctx, tx, ruleID); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
	if err != nil {
		return 0, err
	}
	return inserted, nil
}

// VipByID 查用户套餐与 IM 绑定（docs/10 §8 user_vip）；无记录返回 nil（免费口径）。
// dingtalk_webhook/feishu_webhook 为 biz-service SecretBox v1: 密文时透明解密，
// 历史明文原样透传；密文解密失败或缺主密钥返回明确错误（fail-closed，不把密文当 URL）。
func (s *PGStore) VipByID(ctx context.Context, userID string) (*application.VipRow, error) {
	v := &application.VipRow{}
	found := false
	err := s.do(ctx, func(cctx context.Context) error {
		row := s.db.QueryRowContext(cctx,
			`SELECT plan_type, allow_sms, channel_default,
			        COALESCE(dingtalk_webhook, ''), COALESCE(feishu_webhook, ''),
			        COALESCE(quiet_hours_json, ''), COALESCE(daily_push_limit, 0)
			 FROM user_vip WHERE user_id = $1`, userID)
		var allowSMS int
		if err := row.Scan(&v.PlanType, &allowSMS, &v.ChannelDefault, &v.DingtalkWebhook, &v.FeishuWebhook,
			&v.QuietHoursJSON, &v.DailyPushLimit); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		v.AllowSMS = allowSMS == 1
		found = true
		return nil
	})
	if err != nil || !found {
		return nil, err
	}
	var derr error
	if v.DingtalkWebhook, derr = decryptStoredWebhook(s.ring, "user_vip.dingtalk_webhook", userID, v.DingtalkWebhook); derr != nil {
		return nil, derr
	}
	if v.FeishuWebhook, derr = decryptStoredWebhook(s.ring, "user_vip.feishu_webhook", userID, v.FeishuWebhook); derr != nil {
		return nil, derr
	}
	return v, nil
}

// decryptStoredWebhook 解密 v1: 密文（biz-service SecretBox 同格式同密钥环：HQ_MASTER_KEYS/HQ_MASTER_KEY）。
// 历史明文（无 v1: 前缀）原样返回以兼容存量数据；密文缺密钥或校验失败返回错误且不包含密文本身。
func decryptStoredWebhook(ring *secretx.KeyRing, field, userID, stored string) (string, error) {
	if stored == "" || !strings.HasPrefix(stored, secretx.Prefix+":") {
		return stored, nil
	}
	if ring == nil {
		return "", fmt.Errorf("%s for user %s is encrypted but master keys not configured", field, userID)
	}
	plain, err := ring.Decrypt(stored)
	if err != nil {
		return "", fmt.Errorf("%s decrypt failed for user %s: %w", field, userID, err)
	}
	return plain, nil
}

// DB 暴露底层连接（渠道配置 ConfigProvider / 管理端复用同一连接池）。
func (s *PGStore) DB() *sql.DB { return s.db }

// DeveloperByUser 查开发者推送配置（api_developer_config，docs/10 §6）；无记录返回 nil。
// app_secret 必须为 secretx v1: 密文（docs/13 §四 密钥管理 / 隐私收口）：旧明文不再被运行时接受，
// 由 biz-service 迁移回填密文后生效（fail-closed，避免明文密钥经 notify 出站/日志链路暴露）。
func (s *PGStore) DeveloperByUser(ctx context.Context, userID string) (*application.DeveloperRow, error) {
	d := &application.DeveloperRow{}
	found := false
	err := s.do(ctx, func(cctx context.Context) error {
		row := s.db.QueryRowContext(cctx,
			`SELECT COALESCE(push_mode, ''), COALESCE(hook_url, ''), COALESCE(app_secret, '')
			 FROM api_developer_config WHERE user_id = $1`, userID)
		if err := row.Scan(&d.PushMode, &d.HookURL, &d.AppSecret); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		found = true
		return nil
	})
	if err != nil || !found {
		return nil, err
	}
	if d.AppSecret != "" {
		if !strings.HasPrefix(d.AppSecret, secretx.Prefix+":") {
			return nil, fmt.Errorf("%w: legacy plaintext api_developer_config.app_secret rejected; encrypt to v1: first", secretx.ErrSecret)
		}
		if s.ring == nil {
			return nil, fmt.Errorf("api_developer_config app_secret encrypted but master keys not configured")
		}
		plain, err := s.ring.Decrypt(d.AppSecret)
		if err != nil {
			return nil, fmt.Errorf("app_secret decrypt: %w", err)
		}
		d.AppSecret = plain
	}
	return d, nil
}

// EmailOfUser 查用户邮箱（"user".email，退订按 email 反查用户的唯一键）。
func (s *PGStore) EmailOfUser(ctx context.Context, userID string) (string, error) {
	var email string
	err := s.do(ctx, func(cctx context.Context) error {
		err := s.db.QueryRowContext(cctx,
			`SELECT COALESCE(email, '') FROM "user" WHERE id = $1`, userID).Scan(&email)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return nil
	})
	return email, err
}

// PhoneOfUser 查用户手机号（"user".phone，短信收件人）。
func (s *PGStore) PhoneOfUser(ctx context.Context, userID string) (string, error) {
	var phone string
	err := s.do(ctx, func(cctx context.Context) error {
		err := s.db.QueryRowContext(cctx,
			`SELECT COALESCE(phone, '') FROM "user" WHERE id = $1`, userID).Scan(&phone)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return nil
	})
	return phone, err
}

// InsertSendLogs 批量写通知发送记录（notify_send_log，docs/10 §8）。
func (s *PGStore) InsertSendLogs(ctx context.Context, logs []*application.SendLogRow) error {
	if len(logs) == 0 {
		return nil
	}
	return s.do(ctx, func(cctx context.Context) error {
		return s.insertSendLogs(cctx, logs)
	})
}

func (s *PGStore) insertSendLogs(ctx context.Context, logs []*application.SendLogRow) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, l := range logs {
		ruleID := l.RuleID
		if ruleID == "" {
			ruleID = contract.ZeroUUID
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO notify_send_log
			 (user_id, rule_id, event_id, channel, provider, recipient, provider_msg_id, status, error)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			l.UserID, ruleID, l.EventID, l.Channel, l.Provider,
			application.SanitizeSendLogRecipient(l.Recipient),
			l.ProviderMsgID, l.Status, l.Error); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UnsubResult 邮件退订结果：用户 ID + 被停用的规则快照。
// 调用方必须据此向 rule_bcast 发 DELETE（否则 Flink 广播状态里的规则仍会触发）。
type UnsubResult struct {
	UserID string
	Rules  []*Rule
}

// UnsubscribeByEmail 邮件退订：按收件邮箱停用该用户全部告警规则（docs/10 §4.4）。
func (s *PGStore) UnsubscribeByEmail(ctx context.Context, email string) (*UnsubResult, error) {
	var res *UnsubResult
	err := s.do(ctx, func(cctx context.Context) error {
		var err error
		res, err = s.unsubscribeByEmail(cctx, email)
		return err
	})
	return res, err
}

func (s *PGStore) unsubscribeByEmail(ctx context.Context, email string) (*UnsubResult, error) {
	var uid string
	if err := s.db.QueryRowContext(ctx,
		`SELECT id::text FROM "user" WHERE email = $1`, email).Scan(&uid); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &UnsubResult{UserID: ""}, nil
		}
		return nil, err
	}
	out := &UnsubResult{UserID: uid}
	// 同步 status=0 与 version+1，并通过 RETURNING 返回新版本给 rule_bcast，消除 Flink 版本撞车。
	rs, err := s.db.QueryContext(ctx,
		`UPDATE alert_rule SET status = 0, version = version + 1
		 WHERE user_id = $1 AND status = 1
		 RETURNING id::text, user_id::text, market, symbol, status, version,
		           COALESCE(rule_type, ''), COALESCE("condition"::text, ''), COALESCE(cooldown_sec, 60)`, uid)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		r := &Rule{}
		if err := rs.Scan(&r.ID, &r.UserID, &r.Market, &r.Symbol,
			&r.Status, &r.Version, &r.RuleType, &r.Condition, &r.CooldownSec); err != nil {
			return nil, err
		}
		out.Rules = append(out.Rules, r)
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// RecordDeliveryReceipt 投递回执落库：仅更新该收件地址最近一条 mail 记录状态（docs/10 §5.2）。
func (s *PGStore) RecordDeliveryReceipt(ctx context.Context, email, status string) error {
	return s.do(ctx, func(cctx context.Context) error {
		_, err := s.db.ExecContext(cctx,
			`UPDATE notify_send_log SET status = $1
			 WHERE id = (SELECT id FROM notify_send_log
			             WHERE channel = 'mail' AND recipient = $2
			             ORDER BY created_at DESC LIMIT 1)`,
			status, email)
		return err
	})
}

// MarkSent 批量推进 PENDING -> SENT（幂等，已 ACK 不回退）。
func (s *PGStore) MarkSent(ctx context.Context, deliveryIDs []string) error {
	if len(deliveryIDs) == 0 {
		return nil
	}
	return s.do(ctx, func(cctx context.Context) error {
		return s.markSent(cctx, deliveryIDs)
	})
}

func (s *PGStore) markSent(ctx context.Context, deliveryIDs []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range deliveryIDs {
		if _, err := tx.ExecContext(ctx,
			`UPDATE alert_record SET status = 'SENT' WHERE delivery_id = $1 AND status = 'PENDING'`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Ack 客户端 ACK：PENDING/SENT -> ACKED（幂等，强制 user_id 防 IDOR，契约 K3）。
func (s *PGStore) Ack(ctx context.Context, userID, deliveryID string) (bool, error) {
	var ok bool
	err := s.do(ctx, func(cctx context.Context) error {
		res, err := s.db.ExecContext(cctx,
			`UPDATE alert_record SET status = 'ACKED'
			 WHERE delivery_id = $1 AND user_id = $2 AND status IN ('PENDING','SENT')`,
			deliveryID, userID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		ok = n > 0
		return nil
	})
	return ok, err
}

// DeliveryStats 按规则聚合投递状态（B28 条件质量报表；数据源 alert_record）。
func (s *PGStore) DeliveryStats(ctx context.Context) ([]domain.RuleStat, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT rule_id::text, market, symbol,
		        COUNT(*) FILTER (WHERE status = 'PENDING') AS pending,
		        COUNT(*) FILTER (WHERE status = 'SENT')    AS sent,
		        COUNT(*) FILTER (WHERE status = 'ACKED')   AS acked,
		        COUNT(*) FILTER (WHERE status = 'EXPIRED') AS expired
		 FROM alert_record
		 GROUP BY rule_id, market, symbol
		 ORDER BY acked DESC, sent DESC
		 LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.RuleStat, 0, 32)
	for rows.Next() {
		var st domain.RuleStat
		if err := rows.Scan(&st.RuleID, &st.Market, &st.Symbol, &st.Pending, &st.Sent, &st.Acked, &st.Expired); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// PullPending 补拉：cursor_id > cursor、未 ACK 未过期、按 cursor_id 升序。
func (s *PGStore) PullPending(ctx context.Context, userID string, cursor int64, limit int, now time.Time, window time.Duration) ([]*domain.AlertRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var out []*domain.AlertRecord
	err := s.do(ctx, func(cctx context.Context) error {
		var err error
		out, err = s.pullPending(cctx, userID, cursor, limit, now, window)
		return err
	})
	return out, err
}

func (s *PGStore) pullPending(ctx context.Context, userID string, cursor int64, limit int, now time.Time, window time.Duration) ([]*domain.AlertRecord, error) {
	const q = `SELECT delivery_id, event_id, rule_id::text, user_id::text, market, symbol, title, trigger_at, status, cursor_id
	           FROM alert_record
	           WHERE user_id = $1 AND cursor_id > $2 AND status IN ('PENDING','SENT') AND trigger_at >= $3
	           ORDER BY cursor_id LIMIT $4`
	rows, err := s.db.QueryContext(ctx, q, userID, cursor, now.Add(-window), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.AlertRecord
	for rows.Next() {
		r := &domain.AlertRecord{}
		if err := rows.Scan(&r.DeliveryID, &r.EventID, &r.RuleID, &r.UserID, &r.Market, &r.Symbol,
			&r.Title, &r.TriggerAt, &r.Status, &r.CursorID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ExpireStale 超窗未 ACK 置 EXPIRED（保留窗口 72h）。
func (s *PGStore) ExpireStale(ctx context.Context, now time.Time, window time.Duration) (int64, error) {
	var n int64
	err := s.do(ctx, func(cctx context.Context) error {
		res, err := s.db.ExecContext(cctx,
			`UPDATE alert_record SET status = 'EXPIRED' WHERE status IN ('PENDING','SENT') AND trigger_at < $1`,
			now.Add(-window))
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	return n, err
}

// CleanupSendLogsBefore 批量清理早于保留期的发送记录（数据生命周期，docs/04 §6）。
// PostgreSQL 通过子查询 LIMIT 控制单批删除规模与锁窗口。
func (s *PGStore) CleanupSendLogsBefore(ctx context.Context, before time.Time, limit int) (int64, error) {
	var n int64
	err := s.do(ctx, func(cctx context.Context) error {
		res, err := s.db.ExecContext(cctx,
			`DELETE FROM notify_send_log
			 WHERE id IN (SELECT id FROM notify_send_log WHERE created_at < $1 LIMIT $2)`,
			before, limit)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	return n, err
}

// CleanupAlertRecordsBefore 批量清理早于保留期的终态投递记录（ACKED/EXPIRED，数据生命周期 docs/04 §6 / docs/13 §四）。
// 仅删除终态行，避免误删仍在 72h 补拉窗口内的 PENDING/SENT；通过子查询 LIMIT 控制单批锁窗口。
func (s *PGStore) CleanupAlertRecordsBefore(ctx context.Context, before time.Time, limit int) (int64, error) {
	var n int64
	err := s.do(ctx, func(cctx context.Context) error {
		res, err := s.db.ExecContext(cctx,
			`DELETE FROM alert_record
			 WHERE id IN (
			   SELECT id FROM alert_record
			   WHERE status IN ('ACKED','EXPIRED') AND trigger_at < $1
			   ORDER BY trigger_at
			   LIMIT $2
			 )`, before, limit)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	return n, err
}

// ExportUserData 导出 notify 侧与用户关联的持久化数据（账号数据可携带权，biz-service 内部调用；
// 内部令牌鉴权；单用户最多各 5000 行，避免大响应）。
func (s *PGStore) ExportUserData(ctx context.Context, userID string) (map[string]any, error) {
	var out map[string]any
	err := s.do(ctx, func(cctx context.Context) error {
		out = map[string]any{"user_id": userID}
		logs := make([]map[string]any, 0, 16)
		rows, err := s.db.QueryContext(cctx,
			`SELECT id::text, rule_id::text, event_id, channel, provider, recipient,
			        COALESCE(provider_msg_id,''), status, COALESCE(error,''), created_at
			 FROM notify_send_log WHERE user_id = $1 ORDER BY created_at DESC LIMIT 5000`, userID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, ruleID, eventID, channel, provider, recipient, providerMsgID, status, errMsg string
			var createdAt time.Time
			if err := rows.Scan(&id, &ruleID, &eventID, &channel, &provider, &recipient,
				&providerMsgID, &status, &errMsg, &createdAt); err != nil {
				rows.Close()
				return err
			}
			logs = append(logs, map[string]any{
				"id": id, "rule_id": ruleID, "event_id": eventID, "channel": channel,
				"provider": provider, "recipient": application.SanitizeSendLogRecipient(recipient),
				"provider_msg_id": providerMsgID, "status": status, "error": errMsg,
				"created_at": createdAt.UTC().Format(time.RFC3339Nano),
			})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		alerts := make([]map[string]any, 0, 16)
		arows, err := s.db.QueryContext(cctx,
			`SELECT delivery_id, event_id, rule_id::text, market, symbol, COALESCE(title,''),
			        trigger_at, status, cursor_id
			 FROM alert_record WHERE user_id = $1 ORDER BY trigger_at DESC LIMIT 5000`, userID)
		if err != nil {
			return err
		}
		for arows.Next() {
			var deliveryID, eventID, ruleID, market, symbol, title, status string
			var triggerAt time.Time
			var cursorID int64
			if err := arows.Scan(&deliveryID, &eventID, &ruleID, &market, &symbol, &title,
				&triggerAt, &status, &cursorID); err != nil {
				arows.Close()
				return err
			}
			alerts = append(alerts, map[string]any{
				"delivery_id": deliveryID, "event_id": eventID, "rule_id": ruleID,
				"market": market, "symbol": symbol, "title": title,
				"trigger_at": triggerAt.UTC().Format(time.RFC3339Nano),
				"status":     status, "cursor_id": cursorID,
			})
		}
		if err := arows.Err(); err != nil {
			arows.Close()
			return err
		}
		arows.Close()
		out["notify_send_logs"] = logs
		out["alert_records"] = alerts
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteUserData 账号注销时清理 notify 侧用户关联数据（notify_send_log / alert_record），
// 返回各表删除行数；api_developer_config/user_vip 等归 biz-service 管理，由其事务内处理。
func (s *PGStore) DeleteUserData(ctx context.Context, userID string) (map[string]int64, error) {
	out := map[string]int64{}
	err := s.do(ctx, func(cctx context.Context) error {
		tx, err := s.db.BeginTx(cctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		res, err := tx.ExecContext(cctx, `DELETE FROM notify_send_log WHERE user_id = $1`, userID)
		if err != nil {
			return err
		}
		n1, _ := res.RowsAffected()
		res, err = tx.ExecContext(cctx, `DELETE FROM alert_record WHERE user_id = $1`, userID)
		if err != nil {
			return err
		}
		n2, _ := res.RowsAffected()
		if err := tx.Commit(); err != nil {
			return err
		}
		out["notify_send_log"] = n1
		out["alert_record"] = n2
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
