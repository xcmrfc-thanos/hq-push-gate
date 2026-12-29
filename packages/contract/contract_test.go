package contract

import (
	"math"
	"testing"
)

func TestEventIDAndDeliveryID(t *testing.T) {
	if got := EventID("abc", 3, 1700000000); got != "rabc-v3-w1700000000" {
		t.Fatalf("EventID=%q", got)
	}
	if got := EventID("abc", 0, -42); got != "rabc-v0-w-42" {
		t.Fatalf("EventID zero/neg=%q", got)
	}
	if got := EventID("abc", math.MinInt64, math.MaxInt64); got != "rabc-v-9223372036854775808-w9223372036854775807" {
		t.Fatalf("EventID MinInt64/MaxInt64=%q", got)
	}
	if got := DeliveryID("rabc-v1-w2", "u1"); got != "rabc-v1-w2:uu1" {
		t.Fatalf("DeliveryID=%q", got)
	}
	if got := SymbolKey("A_SHARE", "600000"); got != "A_SHARE:600000" {
		t.Fatalf("SymbolKey=%q", got)
	}
}
