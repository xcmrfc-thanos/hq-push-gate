package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hqpush/gate/services/notify/internal/domain"
)

// Rule 预警规则持久化模型（对应 alert_rule 表）。
type Rule struct {
	ID              string
	UserID          string
	Market          string
	Symbol          string
	Status          int
	Version         int64
	ChannelPrefer   string
	RuleType        string
	Condition       string
	CooldownSec     int64
	EndpointIDsJSON string
	Once            bool
}

// RuleByID 按主键查询预警规则；不存在时返回 (nil, nil)。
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

// DisableOnceRule 事务内停用一次性规则并写入 RULE_DELETE outbox_event。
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

func (s *PGStore) disableOnceRuleTx(ctx context.Context, tx *sql.Tx, id string) error {
	var r Rule
	err := tx.QueryRowContext(ctx,
		`UPDATE alert_rule SET status = 0, version = version + 1
		 WHERE id = $1 AND status = 1
		 RETURNING id::text, user_id::text, market, symbol,
		           COALESCE(rule_type, ''), COALESCE("condition"::text, ''),
		           COALESCE(cooldown_sec, 60), version`,
		id).Scan(&r.ID, &r.UserID, &r.Market, &r.Symbol, &r.RuleType, &r.Condition,
		&r.CooldownSec, &r.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return insertRuleDeleteOutboxTx(ctx, tx, &r)
}

func insertRuleDeleteOutboxTx(ctx context.Context, tx *sql.Tx, r *Rule) error {
	payload, err := json.Marshal(map[string]any{
		"ruleId":      r.ID,
		"version":     r.Version,
		"op":          "DELETE",
		"market":      r.Market,
		"symbol":      r.Symbol,
		"ruleType":    r.RuleType,
		"condition":   r.Condition,
		"cooldownSec": r.CooldownSec,
	})
	if err != nil {
		return err
	}
	eventKey := fmt.Sprintf("rule:%s:v%d", r.ID, r.Version)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO outbox_event
		 (aggregate_type, aggregate_id, event_type, event_key, payload, status, retry_count, next_retry_at)
		 VALUES ('RULE', $1, 'RULE_DELETE', $2, CAST($3 AS jsonb), 'PENDING', 0, NOW())
		 ON CONFLICT (event_key) DO NOTHING`,
		r.ID, eventKey, string(payload))
	return err
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// InsertAlertRecords 幂等批量写入 alert_record（单行免显式事务，单 RTT 使用序列分配 cursor_id 并 RETURNING），
// 返回实际新插入行数。
func (s *PGStore) InsertAlertRecords(ctx context.Context, records []*domain.AlertRecord) (int64, error) {
	if len(records) == 0 {
		return 0, nil
	}
	var n int64
	if len(records) == 1 {
		err := s.do(ctx, func(cctx context.Context) error {
			ok, err := insertOneAlertRecord(cctx, s.db, records[0])
			if err != nil {
				return err
			}
			if ok {
				n = 1
			}
			return nil
		})
		return n, err
	}
	err := s.do(ctx, func(cctx context.Context) error {
		tx, err := s.db.BeginTx(cctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		n, err = s.insertAlertRecordsTx(cctx, tx, records)
		if err != nil {
			return err
		}
		return tx.Commit()
	})
	return n, err
}

func insertOneAlertRecord(ctx context.Context, q rowQuerier, rec *domain.AlertRecord) (bool, error) {
	var cursorID int64
	err := q.QueryRowContext(ctx,
		`INSERT INTO alert_record
		 (delivery_id, event_id, rule_id, user_id, market, symbol, title, trigger_at, status, cursor_id)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9, nextval('alert_record_cursor_seq'))
		 ON CONFLICT (delivery_id) DO NOTHING
		 RETURNING cursor_id`,
		rec.DeliveryID, rec.EventID, rec.RuleID, rec.UserID, rec.Market, rec.Symbol,
		rec.Title, rec.TriggerAt, domain.StatusPending).Scan(&cursorID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rec.CursorID = cursorID
	rec.Status = domain.StatusPending
	return true, nil
}

func (s *PGStore) insertAlertRecordsTx(ctx context.Context, tx *sql.Tx, records []*domain.AlertRecord) (int64, error) {
	inserted := int64(0)
	for _, rec := range records {
		ok, err := insertOneAlertRecord(ctx, tx, rec)
		if err != nil {
			return 0, err
		}
		if ok {
			inserted++
		}
	}
	return inserted, nil
}

// InsertAlertRecordsAndDisableOnce 在同一事务内幂等写入告警记录并停用 once 规则与写发件箱。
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

// MarkSent 批量将投递状态从 PENDING 推进至 SENT（单语句免显式事务，多行使用 = ANY($1) 避免 N+1）。
func (s *PGStore) MarkSent(ctx context.Context, deliveryIDs []string) error {
	if len(deliveryIDs) == 0 {
		return nil
	}
	if len(deliveryIDs) == 1 {
		return s.do(ctx, func(cctx context.Context) error {
			_, err := s.db.ExecContext(cctx,
				`UPDATE alert_record SET status = 'SENT' WHERE delivery_id = $1 AND status = 'PENDING'`,
				deliveryIDs[0])
			return err
		})
	}
	return s.do(ctx, func(cctx context.Context) error {
		_, err := s.db.ExecContext(cctx,
			`UPDATE alert_record SET status = 'SENT' WHERE delivery_id = ANY($1) AND status = 'PENDING'`,
			deliveryIDs)
		return err
	})
}

// Ack 客户端幂等确认（强制绑定 user_id 防止跨用户越权）。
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

// DeliveryStats 按规则聚合投递状态（经 resilience.Executor 熔断保护）。
func (s *PGStore) DeliveryStats(ctx context.Context) ([]domain.RuleStat, error) {
	var out []domain.RuleStat
	err := s.do(ctx, func(cctx context.Context) error {
		rows, err := s.db.QueryContext(cctx,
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
			return err
		}
		defer rows.Close()
		out = make([]domain.RuleStat, 0, 32)
		for rows.Next() {
			var st domain.RuleStat
			if err := rows.Scan(&st.RuleID, &st.Market, &st.Symbol, &st.Pending, &st.Sent, &st.Acked, &st.Expired); err != nil {
				return err
			}
			out = append(out, st)
		}
		return rows.Err()
	})
	return out, err
}

// PullPending 补拉窗口内尚未进入终态的投递记录，按 cursor_id 升序返回。
func (s *PGStore) PullPending(ctx context.Context, userID string, cursor int64, limit int, now time.Time, window time.Duration) ([]*domain.AlertRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var out []*domain.AlertRecord
	err := s.do(ctx, func(cctx context.Context) error {
		const q = `SELECT delivery_id, event_id, rule_id::text, user_id::text, market, symbol, title, trigger_at, status, cursor_id
		           FROM alert_record
		           WHERE user_id = $1 AND cursor_id > $2 AND status IN ('PENDING','SENT') AND trigger_at >= $3
		           ORDER BY cursor_id LIMIT $4`
		rows, err := s.db.QueryContext(cctx, q, userID, cursor, now.Add(-window), limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			r := &domain.AlertRecord{}
			if err := rows.Scan(&r.DeliveryID, &r.EventID, &r.RuleID, &r.UserID, &r.Market, &r.Symbol,
				&r.Title, &r.TriggerAt, &r.Status, &r.CursorID); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// ExpireStale 将超过补拉窗口且未 ACK 的告警记录批量置为 EXPIRED。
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
