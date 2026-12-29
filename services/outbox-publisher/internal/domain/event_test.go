package domain

import (
	"errors"
	"fmt"
	"testing"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/resilience"
)

func testRow(payload string) *OutboxRow {
	return &OutboxRow{ID: "id-1", Payload: payload}
}

func TestBuildRuleMsgFullUpsertAndDelete(t *testing.T) {
	msg, err := BuildRuleMsg(testRow(`{"ruleId":"r-1","version":2,"op":"UPSERT","market":"A_SHARE","symbol":"600519","ruleType":"PRICE_ABOVE","condition":"{\"price\":1800}","cooldownSec":60}`))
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

	delMsg, err := BuildRuleMsg(testRow(`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE","symbol":"600519","ruleType":"PRICE_ABOVE"}`))
	if err != nil {
		t.Fatalf("unexpected delete err: %v", err)
	}
	if delMsg.GetOp() != "DELETE" || delMsg.GetType() != hqv1.RuleType_PRICE_ABOVE || delMsg.GetSymbol() != "600519" {
		t.Fatalf("unexpected delete msg: %+v", delMsg)
	}
}

func TestBuildRuleMsgDefaultsOpToUpsert(t *testing.T) {
	msg, err := BuildRuleMsg(testRow(`{"ruleId":"r-2","version":1,"market":"A_SHARE","symbol":"000001","ruleType":"PRICE_ABOVE"}`))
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
		msg, err := BuildRuleMsg(testRow(payload))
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
		if _, err := BuildRuleMsg(testRow(c)); err == nil {
			t.Fatalf("expected poison error for payload %s", c)
		}
	}
}

func TestClassifyFailureAndRetryBackoff(t *testing.T) {
	if got := ClassifyFailure(resilience.ErrOpen, MaxRetry-1); got != FailureBreakerOpen {
		t.Fatalf("ErrOpen at MaxRetry-1 = %v, want FailureBreakerOpen", got)
	}
	if got := ClassifyFailure(fmt.Errorf("wrapped: %w", resilience.ErrOpen), 0); got != FailureBreakerOpen {
		t.Fatalf("wrapped ErrOpen = %v, want FailureBreakerOpen", got)
	}
	if got := ClassifyFailure(errors.New("broker down"), MaxRetry-1); got != FailureDead {
		t.Fatalf("real failure at MaxRetry-1 = %v, want FailureDead", got)
	}
	if got := ClassifyFailure(errors.New("broker down"), 0); got != FailureRetry {
		t.Fatalf("real failure at retry 0 = %v, want FailureRetry", got)
	}
	if got := RetryBackoff(0); got != 10*time.Second {
		t.Fatalf("RetryBackoff(0) = %v, want 10s", got)
	}
	if got := RetryBackoff(10); got != 320*time.Second {
		t.Fatalf("RetryBackoff(10) = %v, want 320s", got)
	}
}

func TestExtractUserDataDeleteUserID(t *testing.T) {
	uid, err := ExtractUserDataDeleteUserID(testRow(`{"user_id":" u-42 "}`))
	if err != nil || uid != "u-42" {
		t.Fatalf("ExtractUserDataDeleteUserID got (%q, %v), want (u-42, nil)", uid, err)
	}
	for _, p := range []string{`not-json`, `{}`, `{"user_id":""}`, `{"user_id":"   "}`} {
		if _, err := ExtractUserDataDeleteUserID(testRow(p)); err == nil {
			t.Fatalf("payload %s: expected error", p)
		}
	}
}
