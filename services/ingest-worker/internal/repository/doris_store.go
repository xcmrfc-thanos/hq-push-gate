package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

const alertEventInsertChunkSize = 200

// DorisStore 告警明细归档（alert_event -> Doris alert_event_detail，MySQL 协议写入）。
// Doris 不进入实时告警热路径（docs/09 §1）；U0 默认关闭（DorisDSN 为空）。
type DorisStore struct{ db *sql.DB }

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

func (s *DorisStore) Close() error { return s.db.Close() }

// InsertAlertEvents 批量归档告警明细（幂等：event_id 主键 + REPLACE 语义）。
// 单条多值 INSERT，每批最多 200 行，避免逐行往返放大写延迟。
func (s *DorisStore) InsertAlertEvents(ctx context.Context, rows []AlertEventRow) error {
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

// buildAlertEventInsert 生成单条多值 INSERT 语句与绑定参数。
func buildAlertEventInsert(rows []AlertEventRow) (string, []any) {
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

// AlertEventRow 归档行。
type AlertEventRow struct {
	EventID    string
	RuleID     string
	Version    int64
	Market     string
	Symbol     string
	Title      string
	DetailJSON string
	TriggerTS  int64
}
