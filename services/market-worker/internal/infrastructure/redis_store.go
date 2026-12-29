// Package infrastructure 提供 market-worker 基础设施适配器：Redis 路由与快照缓存、无锁懒重连存储与 ClickHouse 批量落库。
package infrastructure

import (
	"context"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/market-worker/internal/domain"
)

// RedisStore 实现订阅路由索引查询、热快照写入与最新闭合 K 线缓存写入。
type RedisStore struct {
	r    *redis.Client
	exec *resilience.Executor
}

// NewRedisStore 创建基于 Redis 客户端的路由与快照存储适配器。
func NewRedisStore(r *redis.Client) *RedisStore { return &RedisStore{r: r} }

// WithExecutor 注入韧性执行器（超时与熔断保护，规范见 docs/architecture/07-adr.md）。
func (s *RedisStore) WithExecutor(exec *resilience.Executor) *RedisStore {
	s.exec = exec
	return s
}

// GatewaysOfSymbols 通过单次 Pipeline 批量查询多个标的的订阅网关集合（symgw:{market}:{symbol}）。
// 单个标的查询失败时跳过并尽量返回其余成功结果，仅全部失败时向上返回错误。
func (s *RedisStore) GatewaysOfSymbols(ctx context.Context, symKeys []string) (map[string][]string, error) {
	out := make(map[string][]string, len(symKeys))
	if len(symKeys) == 0 {
		return out, nil
	}
	var firstErr error
	err := s.exec.DoSync(ctx, func(cctx context.Context) error {
		pipe := s.r.Pipeline()
		cmds := make([]*redis.StringSliceCmd, len(symKeys))
		for i, k := range symKeys {
			cmds[i] = pipe.SMembers(cctx, contract.RedisSymGwPrefix+k)
		}
		_, execErr := pipe.Exec(cctx)
		okCount := 0
		for i, k := range symKeys {
			vals, e := cmds[i].Result()
			if e != nil {
				if firstErr == nil {
					firstErr = e
				}
				continue
			}
			okCount++
			out[k] = vals
		}
		if okCount == 0 && execErr != nil {
			return execErr
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, firstErr
}

// GatewaySlots 返回网关实例当前持有的槽位集合（gwidslots:{gatewayId}）。
func (s *RedisStore) GatewaySlots(ctx context.Context, gatewayID string) ([]uint32, error) {
	vals, err := resilience.DoValueSync(ctx, s.exec, func(cctx context.Context) ([]string, error) {
		return s.r.SMembers(cctx, contract.RedisGwSlotsPfx+gatewayID).Result()
	})
	if err != nil {
		return nil, err
	}
	return parseSlots(vals), nil
}

// GatewaySlotsBatch 通过单次 Pipeline 批量查询多个网关实例持有的槽位集合（gwidslots:{gatewayId}）。
// 单个网关查询失败时跳过并返回其余成功结果，仅全部失败时向上返回错误。
func (s *RedisStore) GatewaySlotsBatch(ctx context.Context, gatewayIDs []string) (map[string][]uint32, error) {
	out := make(map[string][]uint32, len(gatewayIDs))
	if len(gatewayIDs) == 0 {
		return out, nil
	}
	var firstErr error
	err := s.exec.DoSync(ctx, func(cctx context.Context) error {
		pipe := s.r.Pipeline()
		cmds := make([]*redis.StringSliceCmd, len(gatewayIDs))
		for i, gw := range gatewayIDs {
			cmds[i] = pipe.SMembers(cctx, contract.RedisGwSlotsPfx+gw)
		}
		_, execErr := pipe.Exec(cctx)
		okCount := 0
		for i, gw := range gatewayIDs {
			vals, e := cmds[i].Result()
			if e != nil {
				if firstErr == nil {
					firstErr = e
				}
				continue
			}
			okCount++
			out[gw] = parseSlots(vals)
		}
		if okCount == 0 && execErr != nil {
			return execErr
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, firstErr
}

func parseSlots(vals []string) []uint32 {
	out := make([]uint32, 0, len(vals))
	for _, v := range vals {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil {
			out = append(out, uint32(n))
		}
	}
	return out
}

// WriteSnapshots 批量写入行情热快照 snap:{market}:{symbol}（TTL 24h，规范见 docs/architecture/03-data-and-contracts.md）。
func (s *RedisStore) WriteSnapshots(ctx context.Context, ticks []*hqv1.Tick) error {
	return s.exec.DoSync(ctx, func(cctx context.Context) error {
		pipe := s.r.Pipeline()
		for _, t := range ticks {
			key := contract.RedisSnapPrefix + domain.SymbolKey(t.Market, t.Symbol)
			pct := domain.Pct(t.LastPrice, t.PreClose)
			amp := 0.0
			if t.PreClose > 0 {
				amp = (t.High - t.Low) / t.PreClose * 100
			}
			pipe.HSet(cctx, key,
				"last", t.LastPrice,
				"open", t.Open,
				"high", t.High,
				"low", t.Low,
				"pre_close", t.PreClose,
				"pct", pct,
				"vol", t.Volume,
				"amount", t.Amount,
				"amplitude", amp,
				"ts", t.TimestampMs,
			)
			pipe.Expire(cctx, key, 24*time.Hour)
		}
		_, err := pipe.Exec(cctx)
		return err
	})
}

// WriteKlineCur 写入当前闭合 K 线缓存 kline:cur:{market}:{symbol}:{period}（原始 protobuf 字节，TTL 24h）。
func (s *RedisStore) WriteKlineCur(ctx context.Context, market, symbol string, periodMin int, raw []byte) error {
	key := contract.RedisKlineCurPfx + market + ":" + symbol + ":" + strconv.Itoa(periodMin)
	return s.exec.DoSync(ctx, func(cctx context.Context) error {
		return s.r.Set(cctx, key, raw, 24*time.Hour).Err()
	})
}

// WriteKlineCurBatch 通过单次 Pipeline 批量写入当前闭合 K 线缓存（TTL 24h）。
func (s *RedisStore) WriteKlineCurBatch(ctx context.Context, items []domain.KlineCur) error {
	if len(items) == 0 {
		return nil
	}
	return s.exec.DoSync(ctx, func(cctx context.Context) error {
		pipe := s.r.Pipeline()
		for _, it := range items {
			key := contract.RedisKlineCurPfx + it.Market + ":" + it.Symbol + ":" + strconv.Itoa(it.PeriodMin)
			pipe.Set(cctx, key, it.Raw, 24*time.Hour)
		}
		_, err := pipe.Exec(cctx)
		return err
	})
}
