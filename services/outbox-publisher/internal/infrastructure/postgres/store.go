// Package postgres 提供基于 PostgreSQL 18 的 outbox 事件认领、乐观锁状态回写与清理实现。
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/outbox-publisher/internal/domain"
)

// Store 基于 PostgreSQL 18 的 outbox 持久化仓储；原生支持 FOR UPDATE SKIP LOCKED 多副本安全认领。
type Store struct {
	db   *sql.DB
	exec *resilience.Executor
}

// NewStore 打开 PostgreSQL 连接池并返回仓储实例。
func NewStore(dsn string) (*Store, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	return &Store{db: db}, nil
}

// WithBreaker 注入 PostgreSQL 熔断器并封装为 resilience.Executor（见 docs/architecture/07-adr.md）。
func (s *Store) WithBreaker(b *resilience.Breaker) *Store {
	s.exec = resilience.NewExecutor(0, b)
	return s
}

// Close 关闭数据库连接池。
func (s *Store) Close() error { return s.db.Close() }

// Ping 检测数据库连接活性。
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// ClaimPending 原子认领待发布事件（多副本安全）：
//   - expired_ids 使用 FOR UPDATE SKIP LOCKED 将超限到期行置为 FAILED（死信），避免副本间行锁竞争；
//   - candidates 使用 FOR UPDATE SKIP LOCKED 保证同 aggregate_id 仅最老未完成事件先发；
//   - 超时 PROCESSING（updated_at < NOW()-60s）回收时递增 retry_count；
//   - 返回认领后的 updated_at 作为乐观锁令牌，后续状态回写必须匹配。
func (s *Store) ClaimPending(ctx context.Context, limit, maxRetry int) ([]*domain.OutboxRow, error) {
	return resilience.DoValueSync(ctx, s.exec, func(cctx context.Context) ([]*domain.OutboxRow, error) {
		rows, err := s.db.QueryContext(cctx,
			`WITH expired_ids AS (
			   SELECT o.id
			   FROM outbox_event o
			   WHERE o.retry_count >= $2
			     AND ((o.status = 'PENDING' AND o.next_retry_at <= NOW())
			       OR (o.status = 'PROCESSING' AND o.updated_at < NOW() - INTERVAL '60 seconds'))
			   FOR UPDATE SKIP LOCKED
			 ),
			 expired AS (
			   UPDATE outbox_event o
			   SET status = 'FAILED',
			       last_error = COALESCE(NULLIF(o.last_error, ''), 'retry limit exceeded')
			   FROM expired_ids e
			   WHERE o.id = e.id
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
			return nil, err
		}
		defer rows.Close()
		var out []*domain.OutboxRow
		for rows.Next() {
			r := &domain.OutboxRow{}
			var lastErr sql.NullString
			if err := rows.Scan(&r.ID, &r.AggregateID, &r.EventType, &r.EventKey, &r.Payload,
				&r.RetryCount, &lastErr, &r.UpdatedAt); err != nil {
				return nil, err
			}
			r.LastError = lastErr.String
			out = append(out, r)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return out, nil
	})
}

// MarkPublished 标记事件已发布；仅当仍持有效 PROCESSING 租约且 updated_at 匹配时生效。
func (s *Store) MarkPublished(ctx context.Context, id string, expected time.Time) (bool, error) {
	return s.execLeaseUpdate(ctx,
		`UPDATE outbox_event SET status='PUBLISHED', published_at=NOW()
		 WHERE id=$1 AND status='PROCESSING' AND updated_at=$2`, id, expected)
}

// MarkPublishedBatch 批量标记事件已发布；仅当仍持有效 PROCESSING 租约且 updated_at 匹配时生效。
func (s *Store) MarkPublishedBatch(ctx context.Context, ids []string, expected []time.Time) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	if len(ids) != len(expected) {
		return 0, errors.New("mark published batch: mismatched ids and expected lengths")
	}
	if len(ids) == 1 {
		ok, err := s.MarkPublished(ctx, ids[0], expected[0])
		if err != nil {
			return 0, err
		}
		if ok {
			return 1, nil
		}
		return 0, nil
	}
	return resilience.DoValueSync(ctx, s.exec, func(cctx context.Context) (int64, error) {
		res, err := s.db.ExecContext(cctx,
			`UPDATE outbox_event o
			 SET status='PUBLISHED', published_at=NOW()
			 FROM unnest($1::uuid[], $2::timestamptz[]) AS v(id, expected_updated_at)
			 WHERE o.id = v.id AND o.status='PROCESSING' AND o.updated_at = v.expected_updated_at`,
			ids, expected)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	})
}

// MarkFailed 标记可重试失败并递增 retry_count；仅当仍持有效租约时生效。
func (s *Store) MarkFailed(ctx context.Context, id string, expected time.Time, reason string, next time.Time) (bool, error) {
	return s.execLeaseUpdate(ctx,
		`UPDATE outbox_event SET status='PENDING', retry_count=retry_count+1,
		 next_retry_at=$3, last_error=$4
		 WHERE id=$1 AND status='PROCESSING' AND updated_at=$2`,
		id, expected, next, truncateReason(reason))
}

// MarkDeferred 熔断器开路时释放回 PENDING 并延迟调度（不递增 retry_count）；仅当仍持有效租约时生效。
func (s *Store) MarkDeferred(ctx context.Context, id string, expected time.Time, reason string, next time.Time) (bool, error) {
	return s.execLeaseUpdate(ctx,
		`UPDATE outbox_event SET status='PENDING',
		 next_retry_at=$3, last_error=$4
		 WHERE id=$1 AND status='PROCESSING' AND updated_at=$2`,
		id, expected, next, truncateReason(reason))
}

// MarkDead 标记超过重试上限或不可恢复毒丸事件为 FAILED；仅当仍持有效租约时生效。
func (s *Store) MarkDead(ctx context.Context, id string, expected time.Time, reason string) (bool, error) {
	return s.execLeaseUpdate(ctx,
		`UPDATE outbox_event SET status='FAILED', last_error=$3
		 WHERE id=$1 AND status='PROCESSING' AND updated_at=$2`,
		id, expected, truncateReason(reason))
}

// CleanupBefore 批量删除超过保留期的 PUBLISHED 事件（见 docs/architecture/03-data-and-contracts.md）。
func (s *Store) CleanupBefore(ctx context.Context, before time.Time, limit int) (int64, error) {
	return resilience.DoValueSync(ctx, s.exec, func(cctx context.Context) (int64, error) {
		res, err := s.db.ExecContext(cctx,
			`DELETE FROM outbox_event
			 WHERE id IN (
			   SELECT id FROM outbox_event
			   WHERE status='PUBLISHED' AND published_at < $1
			   LIMIT $2
			   FOR UPDATE SKIP LOCKED
			 )`, before, limit)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		return n, nil
	})
}

func (s *Store) execLeaseUpdate(ctx context.Context, query string, args ...any) (bool, error) {
	return resilience.DoValueSync(ctx, s.exec, func(cctx context.Context) (bool, error) {
		res, err := s.db.ExecContext(cctx, query, args...)
		if err != nil {
			return false, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return false, err
		}
		return n > 0, nil
	})
}

// truncateReason 按 rune 截断失败原因至 last_error VARCHAR(512) 安全长度内。
func truncateReason(reason string) string {
	const maxRunes = 480
	r := []rune(reason)
	if len(r) <= maxRunes {
		return reason
	}
	return string(r[:maxRunes])
}
