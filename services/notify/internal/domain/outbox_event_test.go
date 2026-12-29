package domain

import (
	"errors"
	"fmt"
	"testing"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/resilience"
)

func testOutboxRow(payload string) *OutboxRow {
	return &OutboxRow{ID: "id-1", Payload: payload}
}

func TestBuildRuleMsgFullUpsertAndDelete(t *testing.T) {
	msg, err := BuildRuleMsg(testOutboxRow(`{"ruleId":"r-1","version":2,"op":"UPSERT","market":"A_SHARE","symbol":"600519","ruleType":"PRICE_ABOVE","condition":"{\"price\":1800}","cooldownSec":60}`))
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

	delMsg, err := BuildRuleMsg(testOutboxRow(`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE","symbol":"600519","ruleType":"PRICE_ABOVE"}`))
	if err != nil {
		t.Fatalf("unexpected delete err: %v", err)
	}
	if delMsg.GetOp() != "DELETE" || delMsg.GetType() != hqv1.RuleType_PRICE_ABOVE || delMsg.GetSymbol() != "600519" {
		t.Fatalf("unexpected delete msg: %+v", delMsg)
	}
}

func TestBuildRuleMsgDefaultsOpToUpsert(t *testing.T) {
	msg, err := BuildRuleMsg(testOutboxRow(`{"ruleId":"r-2","version":1,"market":"A_SHARE","symbol":"000001","ruleType":"PRICE_ABOVE"}`))
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if msg.GetOp() != "UPSERT" {
		t.Fatalf("expected default op UPSERT, got %q", msg.GetOp())
	}
}

func TestBuildRuleMsgDeleteRequiresMarketSymbolAndRuleType(t *testing.T) {
	cases := []string{
		`{"ruleId":"r-3","version":3,"op":"DELETE"}`,
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE"}`,
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE","symbol":""}`,
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"","symbol":"600519","ruleType":"PRICE_ABOVE"}`,
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE","symbol":"600519"}`,
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE","symbol":"600519","ruleType":""}`,
	}
	for _, payload := range cases {
		msg, err := BuildRuleMsg(testOutboxRow(payload))
		if err == nil || msg != nil {
			t.Fatalf("payload %s: expected error and nil msg, got msg=%+v err=%v", payload, msg, err)
		}
	}
}

func TestBuildRuleMsgPoisonPayloads(t *testing.T) {
	cases := []string{
		`not-json`,
		`{"version":1,"op":"UPSERT","market":"A_SHARE","symbol":"600519","ruleType":"PRICE_ABOVE"}`,
		`{"ruleId":"r-4","version":1,"op":"UPSERT","market":"A_SHARE","symbol":"","ruleType":"PRICE_ABOVE"}`,
		`{"ruleId":"r-4","version":1,"op":"UPSERT","market":"UNKNOWN","symbol":"600519","ruleType":"PRICE_ABOVE"}`,
		`{"ruleId":"r-4","version":1,"op":"UPSERT","market":"A_SHARE","symbol":"600519","ruleType":"NOPE"}`,
		`{"ruleId":"r-4","version":1,"op":"MERGE","market":"A_SHARE","symbol":"600519","ruleType":"PRICE_ABOVE"}`,
	}
	for _, c := range cases {
		if _, err := BuildRuleMsg(testOutboxRow(c)); err == nil {
			t.Fatalf("expected poison error for payload %s", c)
		}
	}
}

func TestClassifyOutboxFailureAndRetryBackoff(t *testing.T) {
	if got := ClassifyOutboxFailure(resilience.ErrOpen, OutboxMaxRetry-1); got != OutboxFailureBreakerOpen {
		t.Fatalf("ErrOpen at OutboxMaxRetry-1 = %v, want OutboxFailureBreakerOpen", got)
	}
	if got := ClassifyOutboxFailure(fmt.Errorf("wrapped: %w", resilience.ErrOpen), 0); got != OutboxFailureBreakerOpen {
		t.Fatalf("wrapped ErrOpen = %v, want OutboxFailureBreakerOpen", got)
	}
	if got := ClassifyOutboxFailure(errors.New("broker down"), OutboxMaxRetry-1); got != OutboxFailureDead {
		t.Fatalf("real failure at OutboxMaxRetry-1 = %v, want OutboxFailureDead", got)
	}
	if got := ClassifyOutboxFailure(errors.New("broker down"), 0); got != OutboxFailureRetry {
		t.Fatalf("real failure at retry 0 = %v, want OutboxFailureRetry", got)
	}
	if got := OutboxRetryBackoff(0); got != 10*time.Second {
		t.Fatalf("OutboxRetryBackoff(0) = %v, want 10s", got)
	}
	if got := OutboxRetryBackoff(10); got != 320*time.Second {
		t.Fatalf("OutboxRetryBackoff(10) = %v, want 320s", got)
	}
}

func TestExtractUserDataDeleteUserID(t *testing.T) {
	uid, err := ExtractUserDataDeleteUserID(testOutboxRow(`{"user_id":" u-42 "}`))
	if err != nil || uid != "u-42" {
		t.Fatalf("ExtractUserDataDeleteUserID got (%q, %v), want (u-42, nil)", uid, err)
	}
	for _, p := range []string{`not-json`, `{}`, `{"user_id":""}`, `{"user_id":"   "}`} {
		if _, err := ExtractUserDataDeleteUserID(testOutboxRow(p)); err == nil {
			t.Fatalf("payload %s: expected error", p)
		}
	}
}
