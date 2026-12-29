package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/hqpush/gate/packages/secretx"
	"github.com/hqpush/gate/services/notify/internal/application"
)

// WebhookEndpointsByUser 查询用户全部已启用多端点（PostgreSQL 原生 BOOLEAN 与 JSONB）；
// 非空 secret 严格要求 v1: 密文并由 HQ_MASTER_KEYS 解密，明文或解密失败一律 fail-closed 跳过
// （参见 docs/architecture/05-security-and-api.md）。
func (s *PGStore) WebhookEndpointsByUser(ctx context.Context, userID string) ([]*application.WebhookEndpointRow, error) {
	var out []*application.WebhookEndpointRow
	err := s.do(ctx, func(cctx context.Context) error {
		rows, err := s.db.QueryContext(cctx,
			`SELECT id::text, user_id::text, name, endpoint_type, url, COALESCE(secret, ''),
			        COALESCE(template_body, ''), trading_hours_only,
			        COALESCE(quiet_hours_json::text, ''), COALESCE(batch_window_sec, 0),
			        COALESCE(health_status, 'healthy'), COALESCE(consecutive_failures, 0),
			        last_error_at
			 FROM user_webhook_endpoint WHERE user_id = $1 AND enabled = TRUE ORDER BY id ASC`, userID)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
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
			if ep.Secret != "" {
				plain, derr := decryptStrictCiphertext(s.ring, "user_webhook_endpoint.secret", ep.Secret)
				if derr != nil {
					slog.Error("skip webhook endpoint: secret decrypt rejected",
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

// RecordEndpointSuccess 外部端点投递成功时重置连续失败计数并恢复 healthy 状态。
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

// RecordEndpointFailure 原子递增端点连续失败次数；达到 threshold 时置为 degraded 并更新 last_error_at，
// 直接通过 RETURNING 返回最新连续失败次数。
func (s *PGStore) RecordEndpointFailure(ctx context.Context, endpointID string, threshold int) (int, error) {
	if strings.TrimSpace(endpointID) == "" {
		return 0, nil
	}
	if threshold < 1 {
		threshold = 1
	}
	var consecutive int
	err := s.do(ctx, func(cctx context.Context) error {
		err := s.db.QueryRowContext(cctx,
			`UPDATE user_webhook_endpoint
			 SET consecutive_failures = consecutive_failures + 1,
			     health_status = CASE WHEN consecutive_failures + 1 >= $2 THEN 'degraded' ELSE health_status END,
			     last_error_at = CASE WHEN consecutive_failures + 1 >= $2 THEN NOW() ELSE last_error_at END
			 WHERE id = $1
			 RETURNING consecutive_failures`,
			endpointID, threshold).Scan(&consecutive)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	return consecutive, err
}

// VipByID 查询用户套餐与推送治理策略（PostgreSQL 原生 BOOLEAN 与 JSONB）；不存在返回 (nil, nil)。
func (s *PGStore) VipByID(ctx context.Context, userID string) (*application.VipRow, error) {
	v := &application.VipRow{}
	found := false
	err := s.do(ctx, func(cctx context.Context) error {
		row := s.db.QueryRowContext(cctx,
			`SELECT plan_type, allow_sms, channel_default,
			        COALESCE(quiet_hours_json::text, ''), COALESCE(daily_push_limit, 0)
			 FROM user_vip WHERE user_id = $1`, userID)
		if err := row.Scan(&v.PlanType, &v.AllowSMS, &v.ChannelDefault,
			&v.QuietHoursJSON, &v.DailyPushLimit); err != nil {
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
	return v, nil
}

// DeveloperByUser 查询开放平台开发者配置（保留 access_key / push_mode / app_secret）；
// 非空 app_secret 严格要求 v1: 密文并 fail-closed 解密。
func (s *PGStore) DeveloperByUser(ctx context.Context, userID string) (*application.DeveloperRow, error) {
	d := &application.DeveloperRow{}
	found := false
	err := s.do(ctx, func(cctx context.Context) error {
		row := s.db.QueryRowContext(cctx,
			`SELECT COALESCE(access_key, ''), COALESCE(push_mode, ''), COALESCE(app_secret, '')
			 FROM api_developer_config WHERE user_id = $1`, userID)
		if err := row.Scan(&d.AccessKey, &d.PushMode, &d.AppSecret); err != nil {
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
		plain, derr := decryptStrictCiphertext(s.ring, "api_developer_config.app_secret", d.AppSecret)
		if derr != nil {
			return nil, derr
		}
		d.AppSecret = plain
	}
	return d, nil
}

// ContactOfUser 单次查询同时返回用户邮箱与手机号，避免投递路径产生两次用户表查询。
func (s *PGStore) ContactOfUser(ctx context.Context, userID string) (email, phone string, err error) {
	err = s.do(ctx, func(cctx context.Context) error {
		e := s.db.QueryRowContext(cctx,
			`SELECT COALESCE(email, ''), COALESCE(phone, '') FROM "user" WHERE id = $1`, userID).
			Scan(&email, &phone)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		return nil
	})
	return email, phone, err
}

// EmailOfUser 查询用户邮箱地址。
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

// PhoneOfUser 查询用户手机号。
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

// CountUserDailySent 统计用户在指定起始时刻以来的成功外部推送条数（Redis 不可用时的日上限回退）。
func (s *PGStore) CountUserDailySent(ctx context.Context, userID string, since time.Time) (int64, error) {
	var count int64
	err := s.do(ctx, func(cctx context.Context) error {
		return s.db.QueryRowContext(cctx,
			`SELECT COUNT(*) FROM notify_send_log
			 WHERE user_id = $1 AND status = 'SENT' AND created_at >= $2`,
			userID, since).Scan(&count)
	})
	return count, err
}

// decryptStrictCiphertext 严格校验并解密 v1: 密文（零明文回退，错误信息不泄漏密文本身）。
func decryptStrictCiphertext(ring *secretx.KeyRing, field, stored string) (string, error) {
	if !strings.HasPrefix(stored, secretx.Prefix+":") {
		return "", fmt.Errorf("%w: plaintext %s rejected; v1 ciphertext required", secretx.ErrSecret, field)
	}
	if ring == nil {
		return "", fmt.Errorf("%w: %s encrypted but HQ_MASTER_KEYS not configured", secretx.ErrSecret, field)
	}
	plain, err := ring.Decrypt(stored)
	if err != nil {
		return "", fmt.Errorf("%w: %s decrypt failed", secretx.ErrSecret, field)
	}
	return plain, nil
}
