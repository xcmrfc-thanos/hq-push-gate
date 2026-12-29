package engine

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/services/market-worker/internal/domain"
)

const (
	// OnceTTL 为单次触发规则在 Redis 中的防重发保留期（30 天 = 2592000 秒）。
	OnceTTL = 2592000 * time.Second

	hydrateActiveRulesSQL = `SELECT id::text, version, market, symbol, rule_type, "condition"::text, cooldown_sec FROM alert_rule WHERE status = 1`
)

// OnceStore 为 once=true 规则提供跨进程/重启的去重持久化端口。
type OnceStore interface {
	ClaimOnce(ctx context.Context, ruleID string, version int64) (claimed bool, err error)
}

// OnceRedisKey 返回单次规则防重发 Redis Key（engine:once:{ruleId}:{ver}）。
func OnceRedisKey(ruleID string, version int64) string {
	return "engine:once:" + ruleID + ":" + strconv.FormatInt(version, 10)
}

// RedisOnceStore 基于 Redis SET NX EX 2592000 实现单次规则跨重启去重。
type RedisOnceStore struct {
	rdb *redis.Client
}

// NewRedisOnceStore 创建基于 Redis 的单次规则去重存储。
func NewRedisOnceStore(rdb *redis.Client) *RedisOnceStore {
	if rdb == nil {
		return nil
	}
	return &RedisOnceStore{rdb: rdb}
}

// ClaimOnce 原子占坑 engine:once:{ruleId}:{ver}（值为 "1"，TTL 2592000s）；已存在返回 false。
func (s *RedisOnceStore) ClaimOnce(ctx context.Context, ruleID string, version int64) (bool, error) {
	if s == nil || s.rdb == nil {
		return true, nil
	}
	return s.rdb.SetNX(ctx, OnceRedisKey(ruleID, version), "1", OnceTTL).Result()
}

type compiledRule struct {
	rule   *hqv1.RuleMsg
	parsed *ParsedCondition // 非法或暂不支持的规则条件为 nil（仅保留版本占位）
}

func (r *compiledRule) isSpike() bool {
	if r == nil || r.parsed == nil {
		return false
	}
	pct, ok := r.parsed.Spec.(*PctChangeSpec)
	return ok && pct.IsSpike()
}

type activeSpikeRule struct {
	rule      *hqv1.RuleMsg
	spec      *PctChangeSpec
	lifecycle LifecyclePolicy
}

type symbolRuleState struct {
	mu          sync.Mutex
	rules       map[string]*compiledRule
	deletedVer  map[string]int64
	lastTrigger map[string]int64
	onceFired   map[string]int64
	spikeWindow *SpikeSlidingWindow
}

func newSymbolRuleState() *symbolRuleState {
	return &symbolRuleState{
		rules:       make(map[string]*compiledRule),
		deletedVer:  make(map[string]int64),
		lastTrigger: make(map[string]int64),
		onceFired:   make(map[string]int64),
	}
}

func (s *symbolRuleState) clearSpikeWindowIfUnused() {
	for _, r := range s.rules {
		if r != nil && r.isSpike() {
			return
		}
	}
	s.spikeWindow = nil
}

// RuleEngine 实现按 market:symbol 分片的内存实时规则匹配引擎（等价于 Flink RuleMatchFunction）。
type RuleEngine struct {
	mu          sync.RWMutex
	symbols     map[string]*symbolRuleState
	onceStore   OnceStore
	metrics     *Metrics
	log         *slog.Logger
	activeRules atomic.Int64
	eventSeq    atomic.Int64
}

// NewRuleEngine 创建实时规则匹配引擎（onceStore、metrics、log 均可选）。
func NewRuleEngine(onceStore OnceStore, metrics *Metrics, log *slog.Logger) *RuleEngine {
	return &RuleEngine{
		symbols:   make(map[string]*symbolRuleState),
		onceStore: onceStore,
		metrics:   metrics,
		log:       log,
	}
}

// ActiveRules 返回当前活跃规则总数。
func (e *RuleEngine) ActiveRules() int64 {
	return e.activeRules.Load()
}

func (e *RuleEngine) adjustActiveRules(delta int64) {
	for {
		cur := e.activeRules.Load()
		next := cur + delta
		if next < 0 {
			next = 0
		}
		if e.activeRules.CompareAndSwap(cur, next) {
			if e.metrics != nil && e.metrics.ActiveRules != nil {
				e.metrics.ActiveRules.WithLabelValues().Set(float64(next))
			}
			return
		}
	}
}

func (e *RuleEngine) recordHit() {
	if e.metrics != nil && e.metrics.RuleHits != nil {
		e.metrics.RuleHits.WithLabelValues().Inc()
	}
}

func (e *RuleEngine) getSymbol(key string) *symbolRuleState {
	e.mu.RLock()
	s := e.symbols[key]
	e.mu.RUnlock()
	return s
}

func (e *RuleEngine) getOrCreateSymbol(key string) *symbolRuleState {
	e.mu.RLock()
	s := e.symbols[key]
	e.mu.RUnlock()
	if s != nil {
		return s
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if s = e.symbols[key]; s != nil {
		return s
	}
	s = newSymbolRuleState()
	e.symbols[key] = s
	return s
}

// ApplyRule 处理 rule_bcast 的 UPSERT / DELETE 广播消息（单调版本与 deletedVer 幂等保护）。
func (e *RuleEngine) ApplyRule(rule *hqv1.RuleMsg) {
	if rule == nil || rule.RuleId == "" {
		return
	}
	key := domain.SymbolKey(rule.Market, rule.Symbol)
	s := e.getOrCreateSymbol(key)
	s.mu.Lock()
	defer s.mu.Unlock()

	ruleID := rule.RuleId
	deleteOp := rule.Op == "DELETE"
	cur := s.rules[ruleID]
	var existingVer int64
	if cur != nil {
		existingVer = cur.rule.Version
	}
	delVer, hasDel := s.deletedVer[ruleID]
	if rule.Version < max(existingVer, delVer) {
		return
	}

	if deleteOp {
		wasSpike := cur != nil && cur.isSpike()
		if cur != nil {
			delete(s.rules, ruleID)
			e.adjustActiveRules(-1)
		}
		delete(s.lastTrigger, ruleID)
		delete(s.onceFired, ruleID)
		if wasSpike {
			s.clearSpikeWindowIfUnused()
		}
		if rule.Version > delVer {
			s.deletedVer[ruleID] = rule.Version
		}
		return
	}

	if (hasDel && rule.Version <= delVer) || (cur != nil && rule.Version <= existingVer) {
		return
	}

	parsed, err := ParseCondition(rule.Type.String(), rule.Condition)
	if err != nil && e.log != nil {
		e.log.Warn("skip invalid or unsupported realtime rule condition",
			"rule_id", ruleID, "type", rule.Type.String(), "err", err)
	}
	wasSpike := cur != nil && cur.isSpike()
	cloned, _ := proto.Clone(rule).(*hqv1.RuleMsg)
	if cloned == nil {
		cloned = rule
	}
	entry := &compiledRule{rule: cloned, parsed: parsed}
	s.rules[ruleID] = entry
	if cur == nil {
		e.adjustActiveRules(1)
	}
	delete(s.lastTrigger, ruleID)
	delete(s.onceFired, ruleID)
	if wasSpike && !entry.isSpike() {
		s.clearSpikeWindowIfUnused()
	}
}

// ProcessTick 对单条行情 Tick 执行对应标的的全部活跃规则匹配，返回触发的 AlertEvent 列表。
func (e *RuleEngine) ProcessTick(ctx context.Context, tick *hqv1.Tick) []*hqv1.AlertEvent {
	if tick == nil {
		return nil
	}
	s := e.getSymbol(domain.SymbolKey(tick.Market, tick.Symbol))
	if s == nil {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.rules) == 0 {
		return nil
	}

	ts := tick.TimestampMs
	nowSec := ts / 1000
	traceID := tick.TraceId
	snap := ToQuoteSnapshot(tick, ts)

	var (
		alerts        []*hqv1.AlertEvent
		activeSpikes  []activeSpikeRule
		maxSpikeWinMs int64
	)

	for _, entry := range s.rules {
		if entry == nil || entry.rule == nil || entry.parsed == nil {
			continue
		}
		rule := entry.rule
		lifecycle := entry.parsed.Lifecycle
		alreadyFired := false
		if lifecycle.Once {
			if firedVer, ok := s.onceFired[rule.RuleId]; ok && firedVer == rule.Version {
				alreadyFired = true
			}
		}
		if !lifecycle.IsActive(ts, alreadyFired, rule.Market.String()) {
			continue
		}
		if pctSpec, ok := entry.parsed.Spec.(*PctChangeSpec); ok && pctSpec.IsSpike() {
			activeSpikes = append(activeSpikes, activeSpikeRule{
				rule: rule, spec: pctSpec, lifecycle: lifecycle,
			})
			if winMs := int64(pctSpec.WindowSec) * 1000; winMs > maxSpikeWinMs {
				maxSpikeWinMs = winMs
			}
			continue
		}
		if !entry.parsed.Spec.Matches(snap, rule.Market.String(), rule.Symbol) {
			continue
		}
		if lastTs, ok := s.lastTrigger[rule.RuleId]; ok && nowSec-(lastTs/1000) < int64(rule.CooldownSec) {
			continue
		}
		if !e.claimOnceIfNeeded(ctx, s, rule, lifecycle) {
			continue
		}
		s.lastTrigger[rule.RuleId] = ts
		if lifecycle.Once {
			s.onceFired[rule.RuleId] = rule.Version
		}
		e.recordHit()
		alerts = append(alerts, BuildStandardAlert(rule, tick, ts, nowSec, e.eventSeq.Add(1), traceID))
	}

	if len(activeSpikes) > 0 {
		alerts = e.evaluateSpikes(ctx, s, activeSpikes, maxSpikeWinMs, tick, ts, nowSec, traceID, alerts)
	}
	return alerts
}

func (e *RuleEngine) evaluateSpikes(
	ctx context.Context,
	s *symbolRuleState,
	activeSpikes []activeSpikeRule,
	maxSpikeWinMs int64,
	tick *hqv1.Tick,
	ts, nowSec int64,
	traceID string,
	alerts []*hqv1.AlertEvent,
) []*hqv1.AlertEvent {
	lastPrice := tick.LastPrice
	if !isFinite(lastPrice) || lastPrice <= 0 {
		return alerts
	}
	if s.spikeWindow == nil {
		s.spikeWindow = &SpikeSlidingWindow{}
	}
	win := s.spikeWindow
	latestTs := ts
	if !win.IsEmpty() && win.LatestTimestamp() > latestTs {
		latestTs = win.LatestTimestamp()
	}
	maxCutoff := latestTs - maxSpikeWinMs
	win.EvictOlderThan(maxCutoff)
	if ts < maxCutoff {
		return alerts
	}

	for _, item := range activeSpikes {
		rule := item.rule
		pctSpec := item.spec
		ruleCutoff := latestTs - int64(pctSpec.WindowSec)*1000
		if ts < ruleCutoff {
			continue
		}
		lastTs, hasLast := s.lastTrigger[rule.RuleId]
		if hasLast && nowSec-(lastTs/1000) < int64(rule.CooldownSec) {
			continue
		}
		effectiveCutoff := ruleCutoff
		if hasLast && lastTs > effectiveCutoff {
			effectiveCutoff = lastTs
		}
		baseline := win.SelectBaselineSince(pctSpec.Direction, lastPrice, effectiveCutoff)
		if isFinite(baseline) && pctSpec.MatchesSpike(baseline, lastPrice) {
			if !e.claimOnceIfNeeded(ctx, s, rule, item.lifecycle) {
				continue
			}
			s.lastTrigger[rule.RuleId] = ts
			if item.lifecycle.Once {
				s.onceFired[rule.RuleId] = rule.Version
			}
			e.recordHit()
			alerts = append(alerts, BuildSpikeAlert(
				rule, pctSpec.Direction, pctSpec.WindowSec, baseline, lastPrice,
				ts, nowSec, e.eventSeq.Add(1), traceID,
			))
		}
	}
	win.Add(ts, lastPrice)
	return alerts
}

func (e *RuleEngine) claimOnceIfNeeded(
	ctx context.Context,
	s *symbolRuleState,
	rule *hqv1.RuleMsg,
	lifecycle LifecyclePolicy,
) bool {
	if !lifecycle.Once || e.onceStore == nil {
		return true
	}
	claimed, err := e.onceStore.ClaimOnce(ctx, rule.RuleId, rule.Version)
	if err != nil {
		if e.log != nil {
			e.log.Warn("claim once rule in redis failed, failing open",
				"rule_id", rule.RuleId, "version", rule.Version, "err", err)
		}
		return true
	}
	if !claimed {
		s.onceFired[rule.RuleId] = rule.Version
		return false
	}
	return true
}

// CleanupExpired 清理 expire_at <= nowMs 的过期规则并记录 deletedVer，返回清理条数。
func (e *RuleEngine) CleanupExpired(nowMs int64) int {
	e.mu.RLock()
	states := make([]*symbolRuleState, 0, len(e.symbols))
	for _, s := range e.symbols {
		states = append(states, s)
	}
	e.mu.RUnlock()

	removedTotal := 0
	for _, s := range states {
		s.mu.Lock()
		var expired []*compiledRule
		hasRemainingSpike := false
		expiredHadSpike := false
		for _, entry := range s.rules {
			if entry == nil || entry.rule == nil {
				continue
			}
			exp := int64(0)
			if entry.parsed != nil {
				exp = entry.parsed.Lifecycle.ExpireAtMs
			}
			spike := entry.isSpike()
			if exp > 0 && exp <= nowMs {
				expired = append(expired, entry)
				expiredHadSpike = expiredHadSpike || spike
			} else if spike {
				hasRemainingSpike = true
			}
		}
		for _, entry := range expired {
			id := entry.rule.RuleId
			delete(s.rules, id)
			delete(s.lastTrigger, id)
			delete(s.onceFired, id)
			e.adjustActiveRules(-1)
			if entry.rule.Version > s.deletedVer[id] {
				s.deletedVer[id] = entry.rule.Version
			}
			removedTotal++
		}
		if expiredHadSpike && !hasRemainingSpike {
			s.spikeWindow = nil
		}
		s.mu.Unlock()
	}
	return removedTotal
}

// HydrateFromPG 启动时从 PostgreSQL 加载全部启用规则（status = 1）；PGDSN 为空时记日志告警并跳过。
func (e *RuleEngine) HydrateFromPG(ctx context.Context, dsn string) (int, error) {
	if strings.TrimSpace(dsn) == "" {
		if e.log != nil {
			e.log.Warn("skip rule PG hydration: MARKET_WORKER_PG_DSN is empty")
		}
		return 0, nil
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return 0, fmt.Errorf("open postgres for rule hydration: %w", err)
	}
	defer func() { _ = db.Close() }()
	return e.HydrateFromDB(ctx, db)
}

// HydrateFromDB 从已打开的 SQL 连接水合 status = 1 规则（便于单测注入）。
func (e *RuleEngine) HydrateFromDB(ctx context.Context, db *sql.DB) (int, error) {
	rows, err := db.QueryContext(ctx, hydrateActiveRulesSQL)
	if err != nil {
		return 0, fmt.Errorf("query active alert rules: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := 0
	for rows.Next() {
		var (
			id, marketStr, symbol, ruleTypeStr, cond string
			version                                  int64
			cooldownSec                              int32
		)
		if err := rows.Scan(&id, &version, &marketStr, &symbol, &ruleTypeStr, &cond, &cooldownSec); err != nil {
			return loaded, fmt.Errorf("scan alert_rule row: %w", err)
		}
		marketVal, ok := hqv1.Market_value[strings.ToUpper(strings.TrimSpace(marketStr))]
		if !ok {
			if e.log != nil {
				e.log.Warn("skip hydrated rule with unknown market", "rule_id", id, "market", marketStr)
			}
			continue
		}
		ruleTypeVal, ok := hqv1.RuleType_value[strings.ToUpper(strings.TrimSpace(ruleTypeStr))]
		if !ok {
			if e.log != nil {
				e.log.Warn("skip hydrated rule with unknown rule_type", "rule_id", id, "rule_type", ruleTypeStr)
			}
			continue
		}
		e.ApplyRule(&hqv1.RuleMsg{
			RuleId:      id,
			Version:     version,
			Op:          "UPSERT",
			Market:      hqv1.Market(marketVal),
			Symbol:      symbol,
			Type:        hqv1.RuleType(ruleTypeVal),
			Condition:   cond,
			CooldownSec: cooldownSec,
		})
		loaded++
	}
	if err := rows.Err(); err != nil {
		return loaded, fmt.Errorf("iterate alert_rule rows: %w", err)
	}
	if e.log != nil {
		e.log.Info("hydrated active rules from postgres", "loaded", loaded, "active", e.ActiveRules())
	}
	return loaded, nil
}
