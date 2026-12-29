package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/ingest-worker/internal/domain"
)

const alertEventInsertChunkSize = 200

// DorisStore 通过 MySQL 协议将 alert_event 批量归档至 Doris alert_event_detail 表（离线归档路径）。
type DorisStore struct{ db *sql.DB }

// NewDorisStore 打开 Doris MySQL 连接池并执行 Ping 探活。
func NewDorisStore(ctx context.Context, dsn string) (*DorisStore, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("doris ping: %w", err)
	}
	return &DorisStore{db: db}, nil
}

// Close 关闭底层 Doris 连接池。
func (s *DorisStore) Close() error { return s.db.Close() }

// InsertAlertEvents 批量幂等写入告警明细（event_id 主键 + REPLACE 语义，每批最多 200 行）。
func (s *DorisStore) InsertAlertEvents(ctx context.Context, rows []domain.AlertEventRow) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for start := 0; start < len(rows); start += alertEventInsertChunkSize {
		end := start + alertEventInsertChunkSize
		if end > len(rows) {
			end = len(rows)
		}
		sqlText, args := buildAlertEventInsert(rows[start:end])
		if _, err := tx.ExecContext(ctx, sqlText, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func buildAlertEventInsert(rows []domain.AlertEventRow) (string, []any) {
	var sb strings.Builder
	sb.WriteString(`INSERT INTO alert_event_detail
		 (event_id, rule_id, rule_version, market, symbol, title, trigger_at, detail_json)
		 VALUES `)
	args := make([]any, 0, len(rows)*8)
	for i, r := range rows {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString("(?, ?, ?, ?, ?, ?, ?, ?)")
		args = append(args, r.EventID, r.RuleID, r.Version, r.Market, r.Symbol, r.Title,
			time.UnixMilli(r.TriggerTS).UTC().Format(time.DateTime), r.DetailJSON)
	}
	return sb.String(), args
}

// DorisSink 实现 application.Sink[domain.AlertEventRow] 落库策略，封装懒重连与韧性执行器。
type DorisSink struct {
	store *LazyStore[*DorisStore]
	exec  *resilience.Executor
}

// NewDorisSink 创建 Doris 告警归档落库策略。
func NewDorisSink(store *LazyStore[*DorisStore], exec *resilience.Executor) *DorisSink {
	return &DorisSink{store: store, exec: exec}
}

// Name 返回落库策略名称用于结构化日志。
func (s *DorisSink) Name() string { return "archive alert_event" }

// Write 在韧性执行器保护下批量归档告警事件到 Doris。
func (s *DorisSink) Write(ctx context.Context, rows []domain.AlertEventRow) error {
	doris, ok := s.store.Get(ctx)
	if !ok {
		return errors.New("doris unavailable")
	}
	return s.exec.DoSync(ctx, func(cctx context.Context) error {
		return doris.InsertAlertEvents(cctx, rows)
	})
}
