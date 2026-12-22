package main

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/outbox-publisher/internal/repository"
)

func row(payload string) *repository.OutboxRow {
	return &repository.OutboxRow{ID: "id-1", Payload: payload}
}

func TestBuildRuleMsgFullUpsert(t *testing.T) {
	msg, err := buildRuleMsg(row(`{"ruleId":"r-1","version":2,"op":"UPSERT","market":"A_SHARE","symbol":"600519","ruleType":"PRICE_ABOVE","condition":"{\"price\":1800}","cooldownSec":60}`))
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if msg.GetRuleId() != "r-1" || msg.GetVersion() != 2 || msg.GetOp() != "UPSERT" {
		t.Fatalf("unexpected identity fields: %+v", msg)
	}
	if msg.GetMarket() != hqv1.Market_A_SHARE || msg.GetType() != hqv1.RuleType_PRICE_ABOVE {
		t.Fatalf("unexpected enums market=%v type=%v", msg.GetMarket(), msg.GetType())
	}
	if msg.GetSymbol() != "600519" || msg.GetCondition() != `{"price":1800}` || msg.GetCooldownSec() != 60 {
		t.Fatalf("unexpected body: %+v", msg)
	}
}

func TestBuildRuleMsgDefaultsOpToUpsert(t *testing.T) {
	msg, err := buildRuleMsg(row(`{"ruleId":"r-2","version":1,"market":"A_SHARE","symbol":"000001","ruleType":"PRICE_ABOVE"}`))
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if msg.GetOp() != "UPSERT" {
		t.Fatalf("expected default op UPSERT, got %q", msg.GetOp())
	}
}

func TestBuildRuleMsgLegacyDeleteFallback(t *testing.T) {
	for _, payload := range []string{
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE","symbol":"600519"}`,
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE","symbol":"600519","ruleType":""}`,
	} {
		msg, err := buildRuleMsg(row(payload))
		if err != nil {
			t.Fatalf("payload %s: unexpected err: %v", payload, err)
		}
		if msg.GetRuleId() != "r-3" || msg.GetVersion() != 3 || msg.GetOp() != "DELETE" {
			t.Fatalf("payload %s: unexpected fields: %+v", payload, msg)
		}
		if msg.GetMarket() != hqv1.Market_A_SHARE || msg.GetSymbol() != "600519" {
			t.Fatalf("payload %s: degraded DELETE must keep market/symbol, got %+v", payload, msg)
		}
	}
}

func TestBuildRuleMsgLegacyDeleteRejectsEmptyMarketOrSymbol(t *testing.T) {
	// K2 降级 DELETE 缺 market/symbol 时绝不能返回空 symbol 消息（否则 Flink "A_SHARE:" 键产生僵尸规则）。
	for _, payload := range []string{
		`{"ruleId":"r-3","version":3,"op":"DELETE"}`,
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE"}`,
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE","symbol":""}`,
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"","symbol":"600519"}`,
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE","ruleType":""}`,
	} {
		msg, err := buildRuleMsg(row(payload))
		if err == nil {
			t.Fatalf("payload %s: expected zombie-delete error, got msg %+v", payload, msg)
		}
		if msg != nil {
			t.Fatalf("payload %s: expected nil msg on error, got %+v", payload, msg)
		}
	}
}

func TestWriteBackContextDetachesCancelKeepsTraceAndBoundsTimeout(t *testing.T) {
	parent, cancel := context.WithCancel(obs.WithTrace(context.Background(), "trace-abc"))
	cancel()

	wb, wbCancel := writeBackContext(parent)
	defer wbCancel()
	if wb.Err() != nil {
		t.Fatalf("write-back ctx must not inherit parent cancellation: %v", wb.Err())
	}
	if got := obs.TraceFromCtx(wb); got != "trace-abc" {
		t.Fatalf("write-back ctx dropped trace_id: %q", got)
	}
	deadline, ok := wb.Deadline()
	if !ok {
		t.Fatal("write-back ctx must have a deadline")
	}
	if remaining := time.Until(deadline); remaining <= 0 || remaining > 3*time.Second {
		t.Fatalf("write-back ctx timeout out of bounds: %v", remaining)
	}
}

func TestClassifyPublishFailureBreakerOpenDoesNotBurnRetry(t *testing.T) {
	if got := classifyPublishFailure(resilience.ErrOpen, maxRetry-1); got != publishFailureBreakerOpen {
		t.Fatalf("ErrOpen at maxRetry-1 = %v, want breaker-open", got)
	}
	if got := classifyPublishFailure(fmt.Errorf("wrapped: %w", resilience.ErrOpen), 0); got != publishFailureBreakerOpen {
		t.Fatalf("wrapped ErrOpen = %v, want breaker-open", got)
	}
	if got := classifyPublishFailure(errors.New("broker down"), maxRetry-1); got != publishFailureDead {
		t.Fatalf("real failure at maxRetry-1 = %v, want dead", got)
	}
	if got := classifyPublishFailure(errors.New("broker down"), 0); got != publishFailureRetry {
		t.Fatalf("real failure at retry 0 = %v, want retry", got)
	}
}

func TestBreakerOpenDelayCoversCooldown(t *testing.T) {
	b := resilience.NewBreaker("outbox_test", resilience.DefaultConfig(), nil)
	got := breakerOpenDelay(b, 100*time.Millisecond)
	if got != b.Config().OpenTimeout || got < time.Second {
		t.Fatalf("breakerOpenDelay = %v, want cooldown %v", got, b.Config().OpenTimeout)
	}
}

func TestBuildRuleMsgPoisonPayloads(t *testing.T) {
	cases := []string{
		`not-json`,
		`{"version":1,"op":"UPSERT","market":"A_SHARE","ruleType":"PRICE_ABOVE"}`,
		`{"ruleId":"r-4","version":1,"op":"UPSERT","market":"UNKNOWN","ruleType":"PRICE_ABOVE"}`,
		`{"ruleId":"r-4","version":1,"op":"UPSERT","market":"A_SHARE","ruleType":"NOPE"}`,
		`{"ruleId":"r-4","version":1,"op":"MERGE","market":"A_SHARE","ruleType":"PRICE_ABOVE"}`,
	}
	for _, c := range cases {
		if _, err := buildRuleMsg(row(c)); err == nil {
			t.Fatalf("expected poison error for payload %s", c)
		}
	}
}
