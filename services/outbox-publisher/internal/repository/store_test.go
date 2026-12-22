package repository

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateReasonRespectsUTF8AndLimit(t *testing.T) {
	short := "boom"
	if got := truncateReason(short); got != short {
		t.Fatalf("short reason changed: %q", got)
	}
	long := strings.Repeat("中", 1000)
	got := truncateReason(long)
	if utf8.RuneCountInString(got) != 480 {
		t.Fatalf("expected 480 runes, got %d", utf8.RuneCountInString(got))
	}
	if !utf8.ValidString(got) {
		t.Fatal("truncated reason must remain valid UTF-8")
	}
}
