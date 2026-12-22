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
	EventType   string // RULE_UPSERT / RULE_DELETE / USER_DATA_DELETE
	EventKey    string
	Payload     string
	RetryCount  int       // 已重试次数（死信判定依据，修复原 id%maxRetry 误判）
	LastError   string    // 最近失败原因（观测用）
	UpdatedAt   time.Time // 认领后的乐观锁 token（状态回写必须携带）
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
// - 超时 PROCESSING（updated_at < NOW()-60s）回收时 retry_count+1，仅认领 retry_count < maxRetry；
// - 重试次数超限（retry_count >= maxRetry）的到期行直接置 FAILED（死信），不再认领；
// - 同 aggregate_id 只允许最老未完成事件先发，避免旧的 RULE_DELETE 被新 UPSERT 越序“复活”；
// - 返回认领后的 updated_at 作为乐观锁 token，后续状态回写必须匹配。
func (s *Store) ClaimPending(ctx context.Context, limit, maxRetry int) ([]*OutboxRow, error) {
	var out []*OutboxRow
	err := s.do(ctx, func(cctx context.Context) error {
		rows, err := s.db.QueryContext(cctx,
			`WITH expired AS (
			   UPDATE outbox_event o
			   SET status = 'FAILED',
			       last_error = COALESCE(NULLIF(o.last_error, ''), 'retry limit exceeded')
			   WHERE o.retry_count >= $2
			     AND ((o.status = 'PENDING' AND o.next_retry_at <= NOW())
			       OR (o.status = 'PROCESSING' AND o.updated_at < NOW() - INTERVAL '60 seconds'))
			   RETURNING o.id
			 ),
			 candidates AS (
			   SELECT o.id
			   FROM outbox_event o
			   WHERE o.retry_count < $2
			     AND ((o.status = 'PENDING' AND o.next_retry_at <= NOW())
			       OR (o.status = 'PROCESSING' AND o.updated_at < NOW() - INTERVAL '60 seconds'))
			     AND NOT EXISTS (
			       SELECT 1 FROM outbox_event e2
			       WHERE e2.aggregate_id = o.aggregate_id
			         AND e2.status IN ('PENDING', 'PROCESSING')
			         AND (e2.created_at, e2.id) < (o.created_at, o.id)
			     )
			   ORDER BY o.created_at, o.id
			   LIMIT $1
			   FOR UPDATE SKIP LOCKED
			 ),
			 claimed AS (
			   UPDATE outbox_event o
			   SET status = 'PROCESSING',
			       retry_count = o.retry_count + CASE WHEN o.status = 'PROCESSING' THEN 1 ELSE 0 END,
			       updated_at = NOW()
			   FROM candidates c
			   WHERE o.id = c.id
			   RETURNING o.id::text AS id, o.aggregate_id::text AS aggregate_id, o.event_type,
			             o.event_key, o.payload::text AS payload, o.retry_count, o.last_error,
			             o.updated_at, o.created_at
			 )
			 SELECT id, aggregate_id, event_type, event_key, payload, retry_count, last_error, updated_at
			 FROM claimed
			 ORDER BY created_at, id`, limit, maxRetry)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = out[:0]
		for rows.Next() {
			r := &OutboxRow{}
			var lastErr sql.NullString
			if err := rows.Scan(&r.ID, &r.AggregateID, &r.EventType, &r.EventKey, &r.Payload,
				&r.RetryCount, &lastErr, &r.UpdatedAt); err != nil {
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

// MarkPublished 发布成功标记（幂等）；仅当仍持有效租约（PROCESSING + updated_at token 匹配）时生效。
// 返回 false 表示租约已过期/被重新认领，本次回写被守卫丢弃。
func (s *Store) MarkPublished(ctx context.Context, id string, expected time.Time) (bool, error) {
	var updated bool
	err := s.do(ctx, func(cctx context.Context) error {
		res, err := s.db.ExecContext(cctx,
			`UPDATE outbox_event SET status='PUBLISHED', published_at=NOW()
			 WHERE id=$1 AND status='PROCESSING' AND updated_at=$2`, id, expected)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		updated = n > 0
		return nil
	})
	return updated, err
}

// MarkFailed 发布失败退避重试；仅当仍持有效租约时生效。
func (s *Store) MarkFailed(ctx context.Context, id string, expected time.Time, reason string, next time.Time) (bool, error) {
	var updated bool
	err := s.do(ctx, func(cctx context.Context) error {
		res, err := s.db.ExecContext(cctx,
			`UPDATE outbox_event SET status='PENDING', retry_count=retry_count+1,
			 next_retry_at=$3, last_error=$4
			 WHERE id=$1 AND status='PROCESSING' AND updated_at=$2`,
			id, expected, next, truncateReason(reason))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		updated = n > 0
		return nil
	})
	return updated, err
}

// MarkDeferred 熔断器开路时释放回 PENDING 并延迟调度；仅当仍持有效租约时生效。
// 与 MarkFailed 不同：不递增 retry_count，避免依赖维护窗口把正常事件烧成 FAILED 死信。
func (s *Store) MarkDeferred(ctx context.Context, id string, expected time.Time, reason string, next time.Time) (bool, error) {
	var updated bool
	err := s.do(ctx, func(cctx context.Context) error {
		res, err := s.db.ExecContext(cctx,
			`UPDATE outbox_event SET status='PENDING',
			 next_retry_at=$3, last_error=$4
			 WHERE id=$1 AND status='PROCESSING' AND updated_at=$2`,
			id, expected, next, truncateReason(reason))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		updated = n > 0
		return nil
	})
	return updated, err
}

// MarkDead 超过重试上限/不可恢复毒丸；仅当仍持有效租约时生效。
func (s *Store) MarkDead(ctx context.Context, id string, expected time.Time, reason string) (bool, error) {
	var updated bool
	err := s.do(ctx, func(cctx context.Context) error {
		res, err := s.db.ExecContext(cctx,
			`UPDATE outbox_event SET status='FAILED', last_error=$3
			 WHERE id=$1 AND status='PROCESSING' AND updated_at=$2`,
			id, expected, truncateReason(reason))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		updated = n > 0
		return nil
	})
	return updated, err
}

// CleanupBefore 批量清理已发布且早于保留期的 outbox 事件（数据生命周期，docs/04 §6）。
// 仅删 PUBLISHED（PENDING/FAILED 保留供排查与重放）；FOR UPDATE SKIP LOCKED 避免与发布认领互相阻塞。
func (s *Store) CleanupBefore(ctx context.Context, before time.Time, limit int) (int64, error) {
	var n int64
	err := s.do(ctx, func(cctx context.Context) error {
		res, err := s.db.ExecContext(cctx,
			`DELETE FROM outbox_event
			 WHERE id IN (
			   SELECT id FROM outbox_event
			   WHERE status='PUBLISHED' AND published_at < $1
			   LIMIT $2
			   FOR UPDATE SKIP LOCKED
			 )`,
			before, limit)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	return n, err
}

// truncateReason 把失败原因截断到 last_error VARCHAR(512) 内（按 rune 截断，避免破坏 UTF-8）。
func truncateReason(reason string) string {
	const maxRunes = 480
	r := []rune(reason)
	if len(r) <= maxRunes {
		return reason
	}
	return string(r[:maxRunes])
}
