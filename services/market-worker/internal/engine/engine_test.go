package engine

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
)

func TestBoardLimitPolicy(t *testing.T) {
	p := BoardLimitPolicy(DefaultBoardLimitPolicy)
	cases := []struct {
		market string
		symbol string
		st     bool
		want   float64
	}{
		{"A_SHARE", "600000", false, 10.0},
		{"", "000001", false, 10.0},
		{"A_SHARE", "300750", false, 20.0},
		{"A_SHARE", "301001", false, 20.0},
		{"A_SHARE", "688981", false, 20.0},
		{"A_SHARE", "689009", false, 20.0},
		{"A_SHARE", "430047", false, 30.0},
		{"A_SHARE", "830799", false, 30.0},
		{"A_SHARE", "920001", false, 30.0},
		{"A_SHARE", "300750", true, 5.0},
		{"HK", "00700", false, 0.0},
		{"US", "AAPL", false, 0.0},
		{"CRYPTO", "BTC-USDT", false, 0.0},
	}
	for _, tc := range cases {
		if got := p(tc.market, tc.symbol, tc.st); got != tc.want {
			t.Fatalf("limitPct(%q,%q,%v)=%v want %v", tc.market, tc.symbol, tc.st, got, tc.want)
		}
	}
	if th := p.ResolveThreshold(nil, "A_SHARE", "600000", false); math.Abs(th-9.8) > 1e-9 {
		t.Fatalf("ResolveThreshold MAIN=%v want 9.8", th)
	}
	if th := p.ResolveThreshold(nil, "A_SHARE", "688981", false); math.Abs(th-19.8) > 1e-9 {
		t.Fatalf("ResolveThreshold STAR=%v want 19.8", th)
	}
	if th := p.ResolveThreshold(nil, "A_SHARE", "830799", false); math.Abs(th-29.8) > 1e-9 {
		t.Fatalf("ResolveThreshold BSE=%v want 29.8", th)
	}
	if th := p.ResolveThreshold(nil, "A_SHARE", "600000", true); math.Abs(th-4.8) > 1e-9 {
		t.Fatalf("ResolveThreshold ST=%v want 4.8", th)
	}
	// 0.01 tick tolerance: preClose=10.0, 9.8% -> 10.98; 10.97 + 0.01 >= 10.98
	if !p.IsLimitUp(10.97, 10.0, 9.8) {
		t.Fatal("expected IsLimitUp true within 0.01 tolerance")
	}
	if p.IsLimitUp(10.96, 10.0, 9.8) {
		t.Fatal("expected IsLimitUp false outside 0.01 tolerance")
	}
	if !p.IsLimitDown(9.03, 10.0, 9.8) {
		t.Fatal("expected IsLimitDown true within 0.01 tolerance")
	}
}

func TestMarketCalendarSessions(t *testing.T) {
	// 2026-07-08 Wednesday
	aOpen := time.Date(2026, 7, 8, 9, 30, 0, 0, locCST).UnixMilli()
	aClose := time.Date(2026, 7, 8, 14, 0, 0, 0, locCST).UnixMilli()
	aLunch := time.Date(2026, 7, 8, 12, 0, 0, 0, locCST).UnixMilli()
	weekend := time.Date(2026, 7, 11, 10, 0, 0, 0, locCST).UnixMilli()
	hkOpen := time.Date(2026, 7, 8, 9, 20, 0, 0, locHKT).UnixMilli()
	usDSTOpen := time.Date(2026, 7, 8, 9, 30, 0, 0, locNY).UnixMilli()
	usWinterClosed := time.Date(2026, 1, 7, 16, 1, 0, 0, locNY).UnixMilli()

	if !WithinTradingSession("A_SHARE", "all", weekend) || !WithinTradingSession("A_SHARE", "", weekend) {
		t.Fatal("fast-path all/empty must return true even on weekend")
	}
	if !WithinTradingSession("CRYPTO", "open", weekend) {
		t.Fatal("CRYPTO must always be active")
	}
	if !WithinTradingSession("A_SHARE", "open", aOpen) || WithinTradingSession("A_SHARE", "close", aOpen) {
		t.Fatal("A_SHARE morning session mismatch")
	}
	if !WithinTradingSession("A_SHARE", "close", aClose) || WithinTradingSession("A_SHARE", "open", aClose) {
		t.Fatal("A_SHARE afternoon session mismatch")
	}
	if WithinTradingSession("A_SHARE", "open", aLunch) || WithinTradingSession("A_SHARE", "open", weekend) {
		t.Fatal("A_SHARE lunch/weekend must be inactive")
	}
	if !WithinTradingSession("HK", "open", hkOpen) {
		t.Fatal("HK 09:20 must be in open session")
	}
	if !WithinTradingSession("US", "open", usDSTOpen) || WithinTradingSession("US", "close", usWinterClosed) {
		t.Fatal("US DST/winter session check failed")
	}
	if WithinTradingSession("A_SHARE", "unknown", aOpen) {
		t.Fatal("unknown session must return false")
	}
}

func TestSpikeSlidingWindow(t *testing.T) {
	var w SpikeSlidingWindow
	for i := 0; i < 600; i++ {
		w.Add(int64(i)*1000, 100.0+float64(i%10))
	}
	if w.Size() != MaxSpikeSamples {
		t.Fatalf("size=%d want %d", w.Size(), MaxSpikeSamples)
	}
	if w.OldestTimestamp() != 88_000 || w.LatestTimestamp() != 599_000 {
		t.Fatalf("ts bounds [%d, %d] want [88000, 599000]", w.OldestTimestamp(), w.LatestTimestamp())
	}

	var w2 SpikeSlidingWindow
	w2.Add(1000, 10.0)
	w2.Add(3000, 10.2)
	w2.Add(2000, 9.8) // out-of-order insert
	if got := w2.SelectBaseline("up", 10.5); got != 9.8 {
		t.Fatalf("up baseline=%v want 9.8", got)
	}
	if got := w2.SelectBaseline("down", 9.5); got != 10.2 {
		t.Fatalf("down baseline=%v want 10.2", got)
	}
	if got := w2.SelectBaselineSince("up", 10.5, 2500); got != 10.2 {
		t.Fatalf("sub-window baseline=%v want 10.2", got)
	}
	w2.EvictOlderThan(2500)
	if w2.Size() != 1 || w2.OldestTimestamp() != 3000 {
		t.Fatalf("after evict size=%d oldest=%d", w2.Size(), w2.OldestTimestamp())
	}
}

type fakeOnceStore struct {
	mu      sync.Mutex
	claimed map[string]bool
	failErr error
}

func (f *fakeOnceStore) ClaimOnce(_ context.Context, ruleID string, version int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failErr != nil {
		return false, f.failErr
	}
	if f.claimed == nil {
		f.claimed = make(map[string]bool)
	}
	key := OnceRedisKey(ruleID, version)
	if f.claimed[key] {
		return false, nil
	}
	f.claimed[key] = true
	return true, nil
}

func TestRuleEngineLifecycleVersioningAndParity(t *testing.T) {
	onceStore := &fakeOnceStore{}
	eng := NewRuleEngine(onceStore, nil, nil)

	// Empty PGDSN gracefully skips hydration.
	if n, err := eng.HydrateFromPG(context.Background(), ""); err != nil || n != 0 {
		t.Fatalf("HydrateFromPG empty got (%d, %v) want (0, nil)", n, err)
	}

	// Standard PRICE_ABOVE with cooldown=60 + alert format parity.
	eng.ApplyRule(&hqv1.RuleMsg{
		RuleId: "r-price", Version: 2, Op: "UPSERT",
		Market: hqv1.Market_A_SHARE, Symbol: "600000",
		Type: hqv1.RuleType_PRICE_ABOVE, Condition: `{"threshold":10.5}`, CooldownSec: 60,
	})
	// Stale version ignored.
	eng.ApplyRule(&hqv1.RuleMsg{
		RuleId: "r-price", Version: 1, Op: "UPSERT",
		Market: hqv1.Market_A_SHARE, Symbol: "600000",
		Type: hqv1.RuleType_PRICE_ABOVE, Condition: `{"threshold":1.0}`, CooldownSec: 60,
	})
	if eng.ActiveRules() != 1 {
		t.Fatalf("ActiveRules=%d want 1", eng.ActiveRules())
	}

	ts1 := time.Date(2026, 7, 8, 10, 0, 0, 0, locCST).UnixMilli()
	evts := eng.ProcessTick(context.Background(), &hqv1.Tick{
		Market: hqv1.Market_A_SHARE, Symbol: "600000",
		TimestampMs: ts1, LastPrice: 11.0, PreClose: 10.0, TraceId: "trace-abc",
	})
	if len(evts) != 1 {
		t.Fatalf("got %d alerts want 1", len(evts))
	}
	evt := evts[0]
	wantEventID := "rr-price-v2-w" + jsonNumberStr(ts1/1000)
	if evt.EventId != wantEventID || evt.Title != "600000 价格预警" || evt.TraceId != "trace-abc" || evt.TriggerTs != ts1 {
		t.Fatalf("unexpected standard alert: %+v", evt)
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(evt.DetailJson), &detail); err != nil {
		t.Fatalf("invalid detail_json: %v", err)
	}
	if detail["rule_type"] != "PRICE_ABOVE" || detail["last"] != 11.0 || detail["pre_close"] != 10.0 || detail["changeRate"] != 10.0 {
		t.Fatalf("unexpected standard detail_json: %s", evt.DetailJson)
	}

	// Within cooldown -> suppressed; after cooldown -> fires again.
	if got := eng.ProcessTick(context.Background(), &hqv1.Tick{
		Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: ts1 + 30_000, LastPrice: 11.1, PreClose: 10.0,
	}); len(got) != 0 {
		t.Fatalf("expected cooldown suppression, got %d", len(got))
	}
	if got := eng.ProcessTick(context.Background(), &hqv1.Tick{
		Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: ts1 + 61_000, LastPrice: 11.2, PreClose: 10.0,
	}); len(got) != 1 {
		t.Fatalf("expected firing after cooldown, got %d", len(got))
	}

	// DELETE version guard: delete v3 blocks v3 UPSERT, allows v4 UPSERT.
	eng.ApplyRule(&hqv1.RuleMsg{RuleId: "r-price", Version: 3, Op: "DELETE", Market: hqv1.Market_A_SHARE, Symbol: "600000"})
	if eng.ActiveRules() != 0 {
		t.Fatalf("ActiveRules after delete=%d want 0", eng.ActiveRules())
	}
	eng.ApplyRule(&hqv1.RuleMsg{
		RuleId: "r-price", Version: 3, Op: "UPSERT",
		Market: hqv1.Market_A_SHARE, Symbol: "600000",
		Type: hqv1.RuleType_PRICE_ABOVE, Condition: `{"threshold":10}`,
	})
	if eng.ActiveRules() != 0 {
		t.Fatal("stale UPSERT <= deletedVer must be ignored")
	}

	// Once rule + simulated restart using shared fakeOnceStore.
	onceRule := &hqv1.RuleMsg{
		RuleId: "r-once", Version: 1, Op: "UPSERT",
		Market: hqv1.Market_A_SHARE, Symbol: "600000",
		Type: hqv1.RuleType_PRICE_ABOVE, Condition: `{"threshold":10,"once":true,"session":"open"}`,
	}
	eng.ApplyRule(onceRule)
	// Outside open session (afternoon) -> must not fire.
	aClose := time.Date(2026, 7, 8, 14, 0, 0, 0, locCST).UnixMilli()
	if got := eng.ProcessTick(context.Background(), &hqv1.Tick{
		Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: aClose, LastPrice: 11.0,
	}); len(got) != 0 {
		t.Fatalf("session=open must not fire in afternoon, got %d", len(got))
	}
	// Inside open session -> fires once, cooldownSec=0 uses ts-seq event_id.
	gotOnce := eng.ProcessTick(context.Background(), &hqv1.Tick{
		Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: ts1, LastPrice: 11.0,
	})
	if len(gotOnce) != 1 || !hasPrefix(gotOnce[0].EventId, "rr-once-v1-w"+jsonNumberStr(ts1)+"-") {
		t.Fatalf("unexpected once event: %+v", gotOnce)
	}
	// New engine instance after restart sharing onceStore must NOT refire.
	restarted := NewRuleEngine(onceStore, nil, nil)
	restarted.ApplyRule(onceRule)
	if got := restarted.ProcessTick(context.Background(), &hqv1.Tick{
		Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: ts1 + 1000, LastPrice: 11.5,
	}); len(got) != 0 {
		t.Fatalf("restarted engine must not refire once rule, got %d", len(got))
	}
	// Redis error fails open cleanly.
	onceStore.failErr = errors.New("redis down")
	engFailOpen := NewRuleEngine(onceStore, nil, nil)
	engFailOpen.ApplyRule(onceRule)
	if got := engFailOpen.ProcessTick(context.Background(), &hqv1.Tick{
		Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: ts1, LastPrice: 11.5,
	}); len(got) != 1 {
		t.Fatalf("expected fail-open on redis error, got %d", len(got))
	}

	// Expire_at + CleanupExpired.
	eng.ApplyRule(&hqv1.RuleMsg{
		RuleId: "r-exp", Version: 1, Op: "UPSERT",
		Market: hqv1.Market_A_SHARE, Symbol: "600000",
		Type: hqv1.RuleType_PRICE_ABOVE, Condition: `{"threshold":10,"expire_at":1000}`,
	})
	if got := eng.ProcessTick(context.Background(), &hqv1.Tick{
		Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: 1001, LastPrice: 12.0,
	}); len(got) != 0 {
		t.Fatalf("expired rule must not fire, got %d", len(got))
	}
	if cleaned := eng.CleanupExpired(1001); cleaned != 1 {
		t.Fatalf("CleanupExpired=%d want 1", cleaned)
	}
}

func TestRuleEngineSpikeParity(t *testing.T) {
	eng := NewRuleEngine(nil, nil, nil)
	eng.ApplyRule(&hqv1.RuleMsg{
		RuleId: "r-spike", Version: 1, Op: "UPSERT",
		Market: hqv1.Market_A_SHARE, Symbol: "000001",
		Type: hqv1.RuleType_PCT_CHANGE, Condition: `{"threshold":3,"direction":"both","window_sec":60}`,
		CooldownSec: 10,
	})
	// Base tick at t=100s price=10.0, then rally +4% at t=120s -> 快速拉升.
	if got := eng.ProcessTick(context.Background(), &hqv1.Tick{
		Market: hqv1.Market_A_SHARE, Symbol: "000001", TimestampMs: 100_000, LastPrice: 10.0,
	}); len(got) != 0 {
		t.Fatalf("first tick should not spike, got %d", len(got))
	}
	upEvts := eng.ProcessTick(context.Background(), &hqv1.Tick{
		Market: hqv1.Market_A_SHARE, Symbol: "000001", TimestampMs: 120_000, LastPrice: 10.4, TraceId: "sp-1",
	})
	if len(upEvts) != 1 || upEvts[0].Title != "000001 快速拉升" || upEvts[0].TraceId != "sp-1" {
		t.Fatalf("unexpected spike up event: %+v", upEvts)
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(upEvts[0].DetailJson), &detail); err != nil {
		t.Fatalf("bad spike detail_json: %v", err)
	}
	if detail["rule_type"] != "PCT_CHANGE" || detail["spike"] != true || detail["direction"] != "both" ||
		detail["window_sec"] != 60.0 || detail["window_pct"] != 4.0 || detail["changeRate"] != 4.0 ||
		detail["ref"] != 10.0 || detail["last"] != 10.4 {
		t.Fatalf("unexpected spike detail_json: %s", upEvts[0].DetailJson)
	}

	// After cooldown, sharp drop from 10.4 to 10.0 (-3.8462%) -> 快速跳水.
	downEvts := eng.ProcessTick(context.Background(), &hqv1.Tick{
		Market: hqv1.Market_A_SHARE, Symbol: "000001", TimestampMs: 135_000, LastPrice: 10.0,
	})
	if len(downEvts) != 1 || downEvts[0].Title != "000001 快速跳水" {
		t.Fatalf("unexpected spike down event: %+v", downEvts)
	}
}

func TestKlineEngineCumulativeDeltaRolloverAndLateDrop(t *testing.T) {
	obsMetrics := obs.NewMetrics()
	engMetrics := NewMetrics(obsMetrics)
	ke := NewKlineEngine(2000, true, engMetrics, nil)

	// Day 1: 2026-07-08 14:58:00 CST (minute bucket m0)
	m0 := time.Date(2026, 7, 8, 14, 58, 0, 0, locCST).UnixMilli()
	// Out-of-order ticks inside m0: t+20s arrives before t+5s.
	ke.ProcessTick(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: m0 + 20_000, LastPrice: 10.5, Volume: 1050, Amount: 10500, TraceId: "t-close"})
	ke.ProcessTick(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: m0 + 5_000, LastPrice: 10.0, Volume: 1000, Amount: 10000, TraceId: "t-open"})
	ke.ProcessTick(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: m0 + 10_000, LastPrice: 10.8, Volume: 1030, Amount: 10300})

	// Minute m1 at m0+62s advances watermark to m0+60s (> m0+59999) -> closes m0.
	m1 := m0 + 60_000
	bars := ke.ProcessTick(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: m1 + 2_000, LastPrice: 10.6, Volume: 1200, Amount: 12000, TraceId: "t-m1"})
	if len(bars) != 1 {
		t.Fatalf("expected 1 closed bar for m0, got %d", len(bars))
	}
	b0 := bars[0]
	// baselineOnFirstTick=true => delta = maxCum - minCum = 50, 500
	if b0.PeriodMin != 1 || b0.BeginTsMs != m0 || b0.Open != 10.0 || b0.High != 10.8 || b0.Low != 10.0 || b0.Close != 10.5 ||
		b0.Volume != 50 || b0.Amount != 500 || b0.TraceId != "t-close" {
		t.Fatalf("unexpected m0 bar: %+v", b0)
	}

	// Late tick for m0 arrives after m0 closed -> dropped + metric incremented.
	if late := ke.ProcessTick(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: m0 + 30_000, LastPrice: 9.0, Volume: 1040, Amount: 10400}); len(late) != 0 {
		t.Fatalf("late tick should not emit, got %d", len(late))
	}
	if dropped := metricVal(t, engMetrics.LateDropped.WithLabelValues()); dropped != 1 {
		t.Fatalf("late_dropped=%v want 1", dropped)
	}

	// FlushDue closes m1 -> delta = 1200 - 1050 = 150, 12000 - 10500 = 1500.
	barsM1 := ke.FlushDue(m1 + 65_000)
	if len(barsM1) != 1 || barsM1[0].Volume != 150 || barsM1[0].Amount != 1500 {
		t.Fatalf("unexpected m1 bar: %+v", barsM1)
	}

	// Day 2 rollover (2026-07-09 09:30:00 CST): cumulative resets to 300 -> delta = 300 (full day-2 cum).
	d2 := time.Date(2026, 7, 9, 9, 30, 0, 0, locCST).UnixMilli()
	ke.ProcessTick(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: d2 + 10_000, LastPrice: 11.0, Volume: 300, Amount: 3300})
	barsD2 := ke.FlushAll()
	if len(barsD2) != 1 || barsD2[0].Volume != 300 || barsD2[0].Amount != 3300 {
		t.Fatalf("expected day rollover delta=(300,3300), got %+v", barsD2)
	}
	if emitted := metricVal(t, engMetrics.KlineEmitted.WithLabelValues()); emitted != 3 {
		t.Fatalf("kline_emitted=%v want 3", emitted)
	}
}

type chanConsumer struct {
	ch chan kafka.Message
}

func (c *chanConsumer) FetchMessage(ctx context.Context) (kafka.Message, error) {
	select {
	case <-ctx.Done():
		return kafka.Message{}, ctx.Err()
	case m := <-c.ch:
		return m, nil
	}
}

func (c *chanConsumer) CommitMessages(context.Context, ...kafka.Message) error { return nil }
func (c *chanConsumer) Close() error                                           { return nil }

type capturePublisher struct {
	mu      sync.Mutex
	byTopic map[string][]kafkax.ProtoRecord
}

func (p *capturePublisher) PublishProtoBatch(_ context.Context, topic string, records []kafkax.ProtoRecord) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byTopic == nil {
		p.byTopic = make(map[string][]kafkax.ProtoRecord)
	}
	p.byTopic[topic] = append(p.byTopic[topic], records...)
	return nil
}

func (p *capturePublisher) count(topic string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.byTopic[topic])
}

func TestRunnerEndToEndAndMetrics(t *testing.T) {
	obsMetrics := obs.NewMetrics()
	engMetrics := NewMetrics(obsMetrics)
	ruleCh := &chanConsumer{ch: make(chan kafka.Message, 8)}
	tickCh := &chanConsumer{ch: make(chan kafka.Message, 8)}
	pub := &capturePublisher{}

	r := NewRunner(RunnerConfig{
		GroupID:        "test-engine",
		KlineGraceMS:   1000,
		FlushTickEvery: 20 * time.Millisecond,
		Writer:         pub,
		Metrics:        engMetrics,
		RuleConsumer:   ruleCh,
		TickConsumer:   tickCh,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()

	ruleRaw, _ := proto.Marshal(&hqv1.RuleMsg{
		RuleId: "r-e2e", Version: 1, Op: "UPSERT",
		Market: hqv1.Market_A_SHARE, Symbol: "600519",
		Type: hqv1.RuleType_PRICE_ABOVE, Condition: `{"threshold":1500}`, CooldownSec: 30,
	})
	ruleCh.ch <- kafka.Message{Topic: contract.TopicRuleBcast, Value: ruleRaw}

	deadline := time.Now().Add(2 * time.Second)
	for r.Rules().ActiveRules() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := metricVal(t, engMetrics.ActiveRules.WithLabelValues()); got != 1 {
		t.Fatalf("market_engine_active_rules=%v want 1", got)
	}

	baseTs := int64(1_700_000_040_000)
	t1Raw, _ := proto.Marshal(&hqv1.Tick{
		Market: hqv1.Market_A_SHARE, Symbol: "600519",
		TimestampMs: baseTs, LastPrice: 1520, PreClose: 1490, Volume: 100, Amount: 152000, TraceId: "tr-1",
	})
	tickCh.ch <- kafka.Message{Topic: contract.TopicTickRaw, Value: t1Raw}

	deadline = time.Now().Add(2 * time.Second)
	for (pub.count(contract.TopicAlertEvent) < 1 || pub.count(contract.TopicSnapshotKline) < 1) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done

	if pub.count(contract.TopicAlertEvent) != 1 {
		t.Fatalf("alert_event published=%d want 1", pub.count(contract.TopicAlertEvent))
	}
	if pub.count(contract.TopicSnapshotKline) != 1 {
		t.Fatalf("snapshot_kline published=%d want 1", pub.count(contract.TopicSnapshotKline))
	}
	if hits := metricVal(t, engMetrics.RuleHits.WithLabelValues()); hits != 1 {
		t.Fatalf("market_engine_rule_hits_total=%v want 1", hits)
	}
	if emitted := metricVal(t, engMetrics.KlineEmitted.WithLabelValues()); emitted != 1 {
		t.Fatalf("market_engine_kline_emitted_total=%v want 1", emitted)
	}
}

func TestEngineRaceConcurrency(t *testing.T) {
	re := NewRuleEngine(&fakeOnceStore{}, nil, nil)
	ke := NewKlineEngine(500, true, nil, nil)

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 1; i <= 50; i++ {
				re.ApplyRule(&hqv1.RuleMsg{
					RuleId: "rule-shared", Version: int64(id*100 + i), Op: "UPSERT",
					Market: hqv1.Market_A_SHARE, Symbol: "600000",
					Type: hqv1.RuleType_PCT_CHANGE, Condition: `{"threshold":1,"direction":"both","window_sec":30}`,
				})
				re.ProcessTick(context.Background(), &hqv1.Tick{
					Market: hqv1.Market_A_SHARE, Symbol: "600000",
					TimestampMs: int64(1_700_000_000_000 + i*1000),
					LastPrice:   10.0 + float64(i%5)*0.5, PreClose: 10.0,
				})
				ke.ProcessTick(&hqv1.Tick{
					Market: hqv1.Market_A_SHARE, Symbol: "600000",
					TimestampMs: int64(1_700_000_000_000 + i*15_000),
					LastPrice:   10.0 + float64(i%3), Volume: float64(i * 10), Amount: float64(i * 100),
				})
				if i%10 == 0 {
					ke.FlushDue(int64(1_700_000_000_000 + i*15_000))
					re.CleanupExpired(int64(1_700_000_000_000 + i*1000))
				}
			}
		}(g)
	}
	wg.Wait()
	_ = ke.FlushAll()
}

func jsonNumberStr(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func hasPrefix(s, p string) bool {
	return len(s) >= len(p) && s[:len(p)] == p
}

func metricVal(t *testing.T, m prometheus.Metric) float64 {
	t.Helper()
	var pb dto.Metric
	if err := m.Write(&pb); err != nil {
		t.Fatalf("write metric: %v", err)
	}
	if pb.Counter != nil {
		return pb.Counter.GetValue()
	}
	if pb.Gauge != nil {
		return pb.Gauge.GetValue()
	}
	t.Fatalf("unsupported metric type: %+v", &pb)
	return 0
}
