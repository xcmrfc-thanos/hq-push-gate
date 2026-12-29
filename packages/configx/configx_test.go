package configx

import (
	"strings"
	"testing"
	"time"
)

func TestEnvAccessors(t *testing.T) {
	t.Setenv("TESTSVC_STR", "hello")
	t.Setenv("TESTSVC_INT", "42")
	t.Setenv("TESTSVC_INT64", "9999999999")
	t.Setenv("TESTSVC_FLOAT", "3.25")
	t.Setenv("TESTSVC_BOOL", "true")
	t.Setenv("TESTSVC_DUR", "150ms")
	t.Setenv("TESTSVC_LIST", " a, b , ,c ")
	t.Setenv("TESTSVC_SLOTS", "0, 2, 5")

	e := New("testsvc")
	if got := e.Str("STR", "def"); got != "hello" {
		t.Fatalf("Str=%q", got)
	}
	if got := e.Str("MISSING", "def"); got != "def" {
		t.Fatalf("Str default=%q", got)
	}
	if got := e.Int("INT", 1); got != 42 {
		t.Fatalf("Int=%d", got)
	}
	if got := e.Int64("INT64", 1); got != 9999999999 {
		t.Fatalf("Int64=%d", got)
	}
	if got := e.Float64("FLOAT", 1.0); got != 3.25 {
		t.Fatalf("Float64=%v", got)
	}
	if got := e.Bool("BOOL", false); !got {
		t.Fatalf("Bool=%v", got)
	}
	if got := e.Duration("DUR", time.Second); got != 150*time.Millisecond {
		t.Fatalf("Duration=%v", got)
	}
	list := e.List("LIST", nil)
	if len(list) != 3 || list[0] != "a" || list[1] != "b" || list[2] != "c" {
		t.Fatalf("List=%v", list)
	}
	slots := e.Uint32List("SLOTS", nil)
	if len(slots) != 3 || slots[0] != 0 || slots[1] != 2 || slots[2] != 5 {
		t.Fatalf("Uint32List=%v", slots)
	}
}

func TestGuardProd(t *testing.T) {
	t.Setenv("HQ_PROFILE", "dev")
	GuardProd([3]string{"SECRET", "dev-secret", "dev-secret"})

	t.Setenv("HQ_PROFILE", "prod")
	GuardProd([3]string{"SECRET", "strong-prod-secret", "dev-secret"})

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected panic for weak credential in prod")
		}
		msg, ok := r.(string)
		if !ok || !strings.Contains(msg, "docs/architecture/05-security-and-api.md") {
			t.Fatalf("unexpected panic message: %v", r)
		}
	}()
	GuardProd([3]string{"SECRET", "dev-secret", "dev-secret"})
}
