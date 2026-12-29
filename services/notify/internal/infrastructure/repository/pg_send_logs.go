package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/services/notify/internal/application"
)

type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insertOneSendLog(ctx context.Context, exec sqlExecer, l *application.SendLogRow) error {
	ruleID := l.RuleID
	if ruleID == "" {
		ruleID = contract.ZeroUUID
	}
	_, err := exec.ExecContext(ctx,
		`INSERT INTO notify_send_log
		 (user_id, rule_id, event_id, channel, provider, recipient, provider_msg_id, status, error)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		l.UserID, ruleID, l.EventID, l.Channel, l.Provider,
		application.SanitizeSendLogRecipient(l.Recipient),
		l.ProviderMsgID, l.Status, l.Error)
	return err
}

// InsertSendLogs 批量写入外部渠道发送审计日志（单行免显式事务，写入前强制剥离敏感附加段）。
func (s *PGStore) InsertSendLogs(ctx context.Context, logs []*application.SendLogRow) error {
	if len(logs) == 0 {
		return nil
	}
	if len(logs) == 1 {
		return s.do(ctx, func(cctx context.Context) error {
			return insertOneSendLog(cctx, s.db, logs[0])
		})
	}
	return s.do(ctx, func(cctx context.Context) error {
		tx, err := s.db.BeginTx(cctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		for _, l := range logs {
			if err := insertOneSendLog(cctx, tx, l); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
}

// UnsubResult 邮件退订结果：归属用户 ID 及本次被停用的规则快照。
type UnsubResult struct {
	UserID string
	Rules  []*Rule
}

// UnsubscribeByEmail 在同一 PostgreSQL 事务内按邮箱停用该用户全部启用规则，
// 并写入对应的 RULE_DELETE outbox_event 保障可靠传播至 Flink。
func (s *PGStore) UnsubscribeByEmail(ctx context.Context, email string) (*UnsubResult, error) {
	var res *UnsubResult
	err := s.do(ctx, func(cctx context.Context) error {
		var err error
		res, err = s.unsubscribeByEmailTx(cctx, email)
		return err
	})
	return res, err
}

func (s *PGStore) unsubscribeByEmailTx(ctx context.Context, email string) (*UnsubResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var uid string
	if err := tx.QueryRowContext(ctx,
		`SELECT id::text FROM "user" WHERE email = $1`, email).Scan(&uid); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &UnsubResult{UserID: ""}, nil
		}
		return nil, err
	}
	out := &UnsubResult{UserID: uid}
	rs, err := tx.QueryContext(ctx,
		`UPDATE alert_rule SET status = 0, version = version + 1
		 WHERE user_id = $1 AND status = 1
		 RETURNING id::text, user_id::text, market, symbol, status, version,
		           COALESCE(rule_type, ''), COALESCE("condition"::text, ''), COALESCE(cooldown_sec, 60)`, uid)
	if err != nil {
		return nil, err
	}
	for rs.Next() {
		r := &Rule{}
		if err := rs.Scan(&r.ID, &r.UserID, &r.Market, &r.Symbol,
			&r.Status, &r.Version, &r.RuleType, &r.Condition, &r.CooldownSec); err != nil {
			rs.Close()
			return nil, err
		}
		out.Rules = append(out.Rules, r)
	}
	if err := rs.Err(); err != nil {
		rs.Close()
		return nil, err
	}
	rs.Close()

	for _, r := range out.Rules {
		if err := insertRuleDeleteOutboxTx(ctx, tx, r); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// RecordDeliveryReceipt 更新指定邮箱最近一条邮件发送日志的回执状态。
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

// CleanupSendLogsBefore 分批删除早于保留期的 notify_send_log 记录。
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

// CleanupAlertRecordsBefore 分批删除早于保留期的终态（ACKED/EXPIRED）告警记录。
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

// ExportUserData 导出 notify 侧用户关联数据（参见 docs/ops/security/user-data.md，单表上限 5000 行）。
func (s *PGStore) ExportUserData(ctx context.Context, userID string) (map[string]any, error) {
	var out map[string]any
	err := s.do(ctx, func(cctx context.Context) error {
		out = map[string]any{"user_id": userID}
		logs, err := s.exportSendLogs(cctx, userID)
		if err != nil {
			return err
		}
		alerts, err := s.exportAlertRecords(cctx, userID)
		if err != nil {
			return err
		}
		out["notify_send_logs"] = logs
		out["alert_records"] = alerts
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *PGStore) exportSendLogs(ctx context.Context, userID string) ([]map[string]any, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id::text, rule_id::text, event_id, channel, provider, recipient,
		        COALESCE(provider_msg_id,''), status, COALESCE(error,''), created_at
		 FROM notify_send_log WHERE user_id = $1 ORDER BY created_at DESC LIMIT 5000`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	logs := make([]map[string]any, 0, 16)
	for rows.Next() {
		var id, ruleID, eventID, ch, provider, recipient, providerMsgID, status, errMsg string
		var createdAt time.Time
		if err := rows.Scan(&id, &ruleID, &eventID, &ch, &provider, &recipient,
			&providerMsgID, &status, &errMsg, &createdAt); err != nil {
			return nil, err
		}
		logs = append(logs, map[string]any{
			"id": id, "rule_id": ruleID, "event_id": eventID, "channel": ch,
			"provider": provider, "recipient": application.SanitizeSendLogRecipient(recipient),
			"provider_msg_id": providerMsgID, "status": status, "error": errMsg,
			"created_at": createdAt.UTC().Format(time.RFC3339Nano),
		})
	}
	return logs, rows.Err()
}

func (s *PGStore) exportAlertRecords(ctx context.Context, userID string) ([]map[string]any, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT delivery_id, event_id, rule_id::text, market, symbol, COALESCE(title,''),
		        trigger_at, status, cursor_id
		 FROM alert_record WHERE user_id = $1 ORDER BY trigger_at DESC LIMIT 5000`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	alerts := make([]map[string]any, 0, 16)
	for rows.Next() {
		var deliveryID, eventID, ruleID, market, symbol, title, status string
		var triggerAt time.Time
		var cursorID int64
		if err := rows.Scan(&deliveryID, &eventID, &ruleID, &market, &symbol, &title,
			&triggerAt, &status, &cursorID); err != nil {
			return nil, err
		}
		alerts = append(alerts, map[string]any{
			"delivery_id": deliveryID, "event_id": eventID, "rule_id": ruleID,
			"market": market, "symbol": symbol, "title": title,
			"trigger_at": triggerAt.UTC().Format(time.RFC3339Nano),
			"status":     status, "cursor_id": cursorID,
		})
	}
	return alerts, rows.Err()
}

// DeleteUserData 在同一事务内清理注销用户的 notify_send_log 与 alert_record 记录。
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
