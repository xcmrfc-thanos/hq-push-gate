package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/market-worker/internal/domain"
)

// ClickHouseStore 实现 tick、K 线与告警明细的幂等批量写入
// （ReplacingMergeTree 结合 event_id 与 ingest_version 去重，规范见 docs/architecture/03-data-and-contracts.md）。
type ClickHouseStore struct {
	conn clickhouse.Conn
}

// NewClickHouseStore 解析 DSN 建立 ClickHouse 连接并执行 Ping 探活。
func NewClickHouseStore(ctx context.Context, dsn string) (*ClickHouseStore, error) {
	opts, err := clickhouse.ParseDSN(dsn)
	if err != nil {
		return nil, err
	}
	conn, err := clickhouse.Open(opts)
	if err != nil {
		return nil, err
	}
	if err := conn.Ping(ctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("clickhouse ping: %w", err)
	}
	return &ClickHouseStore{conn: conn}, nil
}

// Close 关闭底层 ClickHouse 连接。
func (s *ClickHouseStore) Close() error { return s.conn.Close() }

// InsertKlines 批量写入 kline_local，以 event_id(market:symbol:period:begin_ts) + ingest_version 保证幂等。
func (s *ClickHouseStore) InsertKlines(ctx context.Context, rows []domain.KlineRow, version uint64) error {
	if len(rows) == 0 {
		return nil
	}
	stmt, err := s.conn.PrepareBatch(ctx,
		`INSERT INTO kline_local
		 (event_id, ingest_version, market, symbol, period_min, begin_ts,
		  open, high, low, close, volume, amount)`)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = stmt.Abort()
		}
	}()
	buf := make([]byte, 0, 64)
	for _, r := range rows {
		buf = buf[:0]
		buf = append(buf, r.Market...)
		buf = append(buf, ':')
		buf = append(buf, r.Symbol...)
		buf = append(buf, ':')
		buf = strconv.AppendUint(buf, uint64(r.PeriodMin), 10)
		buf = append(buf, ':')
		buf = strconv.AppendInt(buf, r.BeginTS, 10)
		eventID := string(buf)
		if err := stmt.Append(
			eventID, version, r.Market, r.Symbol, r.PeriodMin, r.BeginTS,
			r.Open, r.High, r.Low, r.Close, r.Volume, r.Amount,
		); err != nil {
			return err
		}
	}
	if err := stmt.Send(); err != nil {
		return err
	}
	committed = true
	return nil
}

// InsertTicks 批量写入 tick_local，以 event_id(market:symbol:ts_ms) + ingest_version 保证幂等。
func (s *ClickHouseStore) InsertTicks(ctx context.Context, rows []domain.TickRow, version uint64) error {
	if len(rows) == 0 {
		return nil
	}
	stmt, err := s.conn.PrepareBatch(ctx,
		`INSERT INTO tick_local
		 (event_id, ingest_version, market, symbol, ts_ms,
		  last_price, open, high, low, pre_close, volume, amount)`)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = stmt.Abort()
		}
	}()
	buf := make([]byte, 0, 64)
	for _, r := range rows {
		buf = buf[:0]
		buf = append(buf, r.Market...)
		buf = append(buf, ':')
		buf = append(buf, r.Symbol...)
		buf = append(buf, ':')
		buf = strconv.AppendInt(buf, r.TSMS, 10)
		eventID := string(buf)
		if err := stmt.Append(
			eventID, version, r.Market, r.Symbol, r.TSMS,
			r.LastPrice, r.Open, r.High, r.Low, r.PreClose, r.Volume, r.Amount,
		); err != nil {
			return err
		}
	}
	if err := stmt.Send(); err != nil {
		return err
	}
	committed = true
	return nil
}

// InsertAlertEvents 批量写入 ClickHouse alert_event_detail 告警明细归档表（90 天 TTL）。
func (s *ClickHouseStore) InsertAlertEvents(ctx context.Context, rows []domain.AlertEventRow, version uint64) error {
	if len(rows) == 0 {
		return nil
	}
	stmt, err := s.conn.PrepareBatch(ctx,
		`INSERT INTO alert_event_detail
		 (event_id, ingest_version, rule_id, user_id, market, symbol,
		  trigger_price, trigger_at, channels, status)`)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = stmt.Abort()
		}
	}()
	buf := make([]byte, 0, 64)
	for _, r := range rows {
		eventID := r.EventID
		if eventID == "" {
			buf = buf[:0]
			buf = append(buf, r.RuleID...)
			buf = append(buf, ':')
			buf = append(buf, r.Market...)
			buf = append(buf, ':')
			buf = append(buf, r.Symbol...)
			buf = append(buf, ':')
			buf = strconv.AppendInt(buf, r.TriggerTS, 10)
			eventID = string(buf)
		}
		triggerAt := time.UnixMilli(r.TriggerTS).UTC()
		status := r.Status
		if status == "" {
			status = "TRIGGERED"
		}
		if err := stmt.Append(
			eventID, version, r.RuleID, r.UserID, r.Market, r.Symbol,
			r.TriggerPrice, triggerAt, r.Channels, status,
		); err != nil {
			return err
		}
	}
	if err := stmt.Send(); err != nil {
		return err
	}
	committed = true
	return nil
}

// ClickHouseSink 实现 application.Sink[T] 落库策略，封装懒重连与熔断超时执行器。
type ClickHouseSink[T any] struct {
	name             string
	store            *LazyStore[*ClickHouseStore]
	exec             *resilience.Executor
	dropWhenDisabled bool
	writeFn          func(context.Context, *ClickHouseStore, []T, uint64) error
}

// NewClickHouseTickSink 创建 tick_local ClickHouse 落库策略（未配置 DSN 时自动丢弃并推进位移）。
func NewClickHouseTickSink(store *LazyStore[*ClickHouseStore], exec *resilience.Executor) *ClickHouseSink[domain.TickRow] {
	return &ClickHouseSink[domain.TickRow]{
		name:             "insert ticks",
		store:            store,
		exec:             exec,
		dropWhenDisabled: true,
		writeFn: func(ctx context.Context, s *ClickHouseStore, rows []domain.TickRow, ver uint64) error {
			return s.InsertTicks(ctx, rows, ver)
		},
	}
}

// NewClickHouseKlineSink 创建 kline_local ClickHouse 落库策略。
func NewClickHouseKlineSink(store *LazyStore[*ClickHouseStore], exec *resilience.Executor) *ClickHouseSink[domain.KlineRow] {
	return &ClickHouseSink[domain.KlineRow]{
		name:  "archive snapshot_kline",
		store: store,
		exec:  exec,
		writeFn: func(ctx context.Context, s *ClickHouseStore, rows []domain.KlineRow, ver uint64) error {
			return s.InsertKlines(ctx, rows, ver)
		},
	}
}

// NewClickHouseAlertSink 创建 alert_event_detail ClickHouse 告警归档落库策略。
func NewClickHouseAlertSink(store *LazyStore[*ClickHouseStore], exec *resilience.Executor) *ClickHouseSink[domain.AlertEventRow] {
	return &ClickHouseSink[domain.AlertEventRow]{
		name:  "archive alert_event",
		store: store,
		exec:  exec,
		writeFn: func(ctx context.Context, s *ClickHouseStore, rows []domain.AlertEventRow, ver uint64) error {
			return s.InsertAlertEvents(ctx, rows, ver)
		},
	}
}

// Name 返回落库策略名称用于结构化日志。
func (s *ClickHouseSink[T]) Name() string { return s.name }

// Write 在韧性执行器保护下批量写入 ClickHouse。
func (s *ClickHouseSink[T]) Write(ctx context.Context, rows []T) error {
	ck, ok := s.store.Get(ctx)
	if !ok {
		if !s.store.Enabled() && s.dropWhenDisabled {
			return nil
		}
		return errors.New("clickhouse unavailable")
	}
	ver := uint64(time.Now().UnixMicro())
	return s.exec.DoSync(ctx, func(cctx context.Context) error {
		return s.writeFn(cctx, ck, rows, ver)
	})
}
