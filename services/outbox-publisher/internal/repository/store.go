// Package repository outbox 事件读取与状态回写（PostgreSQL 18）。
package repository

import (
	"context"
	"database/sql"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hqpush/gate/packages/resilience"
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
type Store struct {
	db      *sql.DB
	breaker *resilience.Breaker
}

func NewStore(dsn string) (*Store, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	return &Store{db: db}, nil
}

// WithBreaker 注入 PostgreSQL 调用熔断/超时保护（docs/13 §三）。
func (s *Store) WithBreaker(b *resilience.Breaker) *Store {
	s.breaker = b
	return s
}

func (s *Store) do(ctx context.Context, fn func(context.Context) error) error {
	if s.breaker == nil {
		return fn(ctx)
	}
	return s.breaker.Do(ctx, fn)
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// ClaimPending 原子认领待发布事件（多副本安全）：FOR UPDATE SKIP LOCKED 单语句
// 把选中行置为 PROCESSING 并返回，副本间不会重复发布。
// 崩溃残留的 PROCESSING 超过 60s 后由 updated_at 触发条件自动重新认领。
func (s *Store) ClaimPending(ctx context.Context, limit int) ([]*OutboxRow, error) {
	var out []*OutboxRow
	err := s.do(ctx, func(cctx context.Context) error {
		rows, err := s.db.QueryContext(cctx,
			`WITH candidates AS (
			   SELECT id FROM outbox_event
			   WHERE (status = 'PENDING' AND next_retry_at <= NOW())
			      OR (status = 'PROCESSING' AND updated_at < NOW() - INTERVAL '60 seconds')
			   ORDER BY created_at, id
			   LIMIT $1
			   FOR UPDATE SKIP LOCKED
			 )
			 UPDATE outbox_event o
			 SET status = 'PROCESSING'
			 FROM candidates c
			 WHERE o.id = c.id
			 RETURNING o.id::text, o.aggregate_id::text, o.event_type, o.event_key,
			           o.payload::text, o.retry_count, o.last_error`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = out[:0]
		for rows.Next() {
			r := &OutboxRow{}
			var lastErr sql.NullString
			if err := rows.Scan(&r.ID, &r.AggregateID, &r.EventType, &r.EventKey, &r.Payload,
				&r.RetryCount, &lastErr); err != nil {
				return err
			}
			r.LastError = lastErr.String
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// MarkPublished 发布成功标记（幂等）。
func (s *Store) MarkPublished(ctx context.Context, id string) error {
	return s.do(ctx, func(cctx context.Context) error {
		_, err := s.db.ExecContext(cctx,
			`UPDATE outbox_event SET status='PUBLISHED', published_at=NOW() WHERE id=$1`, id)
		return err
	})
}

// MarkFailed 发布失败退避重试；超过 MAX_RETRY 置 FAILED 由人工处理（可观测、可重放）。
func (s *Store) MarkFailed(ctx context.Context, id string, reason string, next time.Time) error {
	return s.do(ctx, func(cctx context.Context) error {
		_, err := s.db.ExecContext(cctx,
			`UPDATE outbox_event SET status='PENDING', retry_count=retry_count+1,
			 next_retry_at=$1, last_error=$2 WHERE id=$3`, next, reason, id)
		return err
	})
}

// MarkDead 超过重试上限。
func (s *Store) MarkDead(ctx context.Context, id string, reason string) error {
	return s.do(ctx, func(cctx context.Context) error {
		_, err := s.db.ExecContext(cctx,
			`UPDATE outbox_event SET status='FAILED', last_error=$1 WHERE id=$2`, reason, id)
		return err
	})
}

// CleanupBefore 批量清理已发布且早于保留期的 outbox 事件（数据生命周期，docs/04 §6）。
// 仅删 PUBLISHED（PENDING/FAILED 保留供排查与重放）；PostgreSQL 通过子查询 LIMIT 控制锁窗口。
func (s *Store) CleanupBefore(ctx context.Context, before time.Time, limit int) (int64, error) {
	var n int64
	err := s.do(ctx, func(cctx context.Context) error {
		res, err := s.db.ExecContext(cctx,
			`DELETE FROM outbox_event
			 WHERE id IN (SELECT id FROM outbox_event WHERE status='PUBLISHED' AND published_at < $1 LIMIT $2)`,
			before, limit)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	return n, err
}
