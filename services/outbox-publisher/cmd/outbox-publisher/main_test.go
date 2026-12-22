package main

import (
	"testing"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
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
		`{"ruleId":"r-3","version":3,"op":"DELETE"}`,
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE"}`,
		`{"ruleId":"r-3","version":3,"op":"DELETE","market":"A_SHARE","ruleType":""}`,
	} {
		msg, err := buildRuleMsg(row(payload))
		if err != nil {
			t.Fatalf("payload %s: unexpected err: %v", payload, err)
		}
		if msg.GetRuleId() != "r-3" || msg.GetVersion() != 3 || msg.GetOp() != "DELETE" {
			t.Fatalf("payload %s: unexpected fields: %+v", payload, msg)
		}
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
