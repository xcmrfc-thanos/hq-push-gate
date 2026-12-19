// Package repository outbox 事件读取与状态回写（PostgreSQL 18）。
package repository

import (
	"context"
	"database/sql"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// OutboxRow outbox_event 行。
type OutboxRow struct {
	ID          string
	AggregateID string
	EventType   string // RULE_UPSERT / RULE_DELETE
	EventKey    string
	Payload     string
	RetryCount  int    // 已重试次数（死信判定依据，修复原 id%maxRetry 误判）
	LastError   string // 最近失败原因（观测用）
}

// Store outbox 持久化。
// U0 单实例：按 id 轮询发布（at-least-once，Flink/下游按 rule version 幂等去重）；
// PostgreSQL 18 原生支持 FOR UPDATE SKIP LOCKED，多副本扩展时可无锁冲突认领。
type Store struct{ db *sql.DB }

func NewStore(dsn string) (*Store, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// Pending 读取待发布事件（按 id 升序，保证规则版本顺序）；带出 retry_count 供死信判定。
func (s *Store) Pending(ctx context.Context, limit int) ([]*OutboxRow, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id::text, aggregate_id::text, event_type, event_key, payload::text, retry_count, last_error
		 FROM outbox_event
		 WHERE status = 'PENDING' AND next_retry_at <= NOW()
		 ORDER BY created_at, id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*OutboxRow
	for rows.Next() {
		r := &OutboxRow{}
		var lastErr sql.NullString
		if err := rows.Scan(&r.ID, &r.AggregateID, &r.EventType, &r.EventKey, &r.Payload,
			&r.RetryCount, &lastErr); err != nil {
			return nil, err
		}
		r.LastError = lastErr.String
		out = append(out, r)
	}
	return out, rows.Err()
}

// MarkPublished 发布成功标记（幂等）。
func (s *Store) MarkPublished(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE outbox_event SET status='PUBLISHED', published_at=NOW() WHERE id=$1`, id)
	return err
}

// MarkFailed 发布失败退避重试；超过 MAX_RETRY 置 FAILED 由人工处理（可观测、可重放）。
func (s *Store) MarkFailed(ctx context.Context, id string, reason string, next time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE outbox_event SET status='PENDING', retry_count=retry_count+1,
		 next_retry_at=$1, last_error=$2 WHERE id=$3`, next, reason, id)
	return err
}

// MarkDead 超过重试上限。
func (s *Store) MarkDead(ctx context.Context, id string, reason string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE outbox_event SET status='FAILED', last_error=$1 WHERE id=$2`, reason, id)
	return err
}

// CleanupBefore 批量清理已发布且早于保留期的 outbox 事件（数据生命周期，docs/04 §6）。
// 仅删 PUBLISHED（PENDING/FAILED 保留供排查与重放）；PostgreSQL 通过子查询 LIMIT 控制锁窗口。
func (s *Store) CleanupBefore(ctx context.Context, before time.Time, limit int) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM outbox_event
		 WHERE id IN (SELECT id FROM outbox_event WHERE status='PUBLISHED' AND published_at < $1 LIMIT $2)`,
		before, limit)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
