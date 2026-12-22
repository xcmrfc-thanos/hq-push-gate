// Package repository 基础设施适配器：Redis 路由索引/快照写入。
package repository

import (
	"context"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/quote-push/internal/domain"
)

// RedisStore 路由索引与快照访问。
type RedisStore struct {
	r       *redis.Client
	breaker *resilience.Breaker
}

func NewRedisStore(r *redis.Client) *RedisStore { return &RedisStore{r: r} }

// WithBreaker 注入 Redis 调用熔断/超时保护（docs/13 §三）。
func (s *RedisStore) WithBreaker(b *resilience.Breaker) *RedisStore {
	s.breaker = b
	return s
}

func (s *RedisStore) do(ctx context.Context, fn func(context.Context) error) error {
	if s.breaker == nil {
		return fn(ctx)
	}
	return s.breaker.Do(ctx, fn)
}

// SymbolGateways 返回订阅某 symbol 的 gateway 实例集合（symgw:{market}:{symbol}）。
func (s *RedisStore) SymbolGateways(ctx context.Context, symKey string) ([]string, error) {
	var out []string
	err := s.do(ctx, func(cctx context.Context) error {
		var e error
		out, e = s.r.SMembers(cctx, contract.RedisSymGwPrefix+symKey).Result()
		return e
	})
	return out, err
}

// GatewaysOfSymbols 单次 Pipeline 批量 SMEMBERS 查询多个 symbol 的订阅网关集合。
// 单个 symbol 查询失败时跳过该 symbol，尽量返回其余成功结果（仅全部失败时返回错误）。
func (s *RedisStore) GatewaysOfSymbols(ctx context.Context, symKeys []string) (map[string][]string, error) {
	out := make(map[string][]string, len(symKeys))
	if len(symKeys) == 0 {
		return out, nil
	}
	var firstErr error
	err := s.do(ctx, func(cctx context.Context) error {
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

// GatewaySlots 返回实例租约持有的槽位（gwidslots:{gatewayId}）。
func (s *RedisStore) GatewaySlots(ctx context.Context, gatewayID string) ([]uint32, error) {
	var vals []string
	if err := s.do(ctx, func(cctx context.Context) error {
		var e error
		vals, e = s.r.SMembers(cctx, contract.RedisGwSlotsPfx+gatewayID).Result()
		return e
	}); err != nil {
		return nil, err
	}
	out := make([]uint32, 0, len(vals))
	for _, v := range vals {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil {
			out = append(out, uint32(n))
		}
	}
	return out, nil
}

// WriteSnapshots 批量写热快照 snap:{market}:{symbol}（TTL 1d，docs/04 §5）。
// 涨跌幅 pct 由 last/pre_close 计算。
func (s *RedisStore) WriteSnapshots(ctx context.Context, ticks []*hqv1.Tick) error {
	return s.do(ctx, func(cctx context.Context) error {
		pipe := s.r.Pipeline()
		for _, t := range ticks {
			key := contract.RedisSnapPrefix + t.Market.String() + ":" + t.Symbol
			pipe.HSet(cctx, key, map[string]any{
				"last":      t.LastPrice,
				"pct":       domain.Pct(t.LastPrice, t.PreClose),
				"vol":       t.Volume,
				"amount":    t.Amount,
				"pre_close": t.PreClose,
				"ts":        t.TimestampMs,
			})
			pipe.Expire(cctx, key, 24*time.Hour)
		}
		_, err := pipe.Exec(cctx)
		return err
	})
}

// WriteKlineCur 写当前闭合 K 线 kline:cur:{market}:{symbol}:{period}
// （订阅即回补的"当前值"；值 = 原始 proto 字节，TTL 1d。docs/12 B21）。
func (s *RedisStore) WriteKlineCur(ctx context.Context, market, symbol string, periodMin int, raw []byte) error {
	key := contract.RedisKlineCurPfx + market + ":" + symbol + ":" + strconv.Itoa(periodMin)
	return s.do(ctx, func(cctx context.Context) error {
		return s.r.Set(cctx, key, raw, 24*time.Hour).Err()
	})
}
