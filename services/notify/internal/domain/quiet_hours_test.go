package domain

import (
	"testing"
	"time"
)

func TestQuietHoursCrossMidnightAndTimezone(t *testing.T) {
	raw := `{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}`
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load loc: %v", err)
	}
	cases := []struct {
		name string
		at   time.Time
		want bool
	}{
		{"before start", time.Date(2026, 12, 15, 21, 59, 0, 0, loc), false},
		{"start inclusive", time.Date(2026, 12, 15, 22, 0, 0, 0, loc), true},
		{"midnight crossing active", time.Date(2026, 12, 16, 0, 30, 0, 0, loc), true},
		{"before end active", time.Date(2026, 12, 16, 7, 59, 0, 0, loc), true},
		{"end exclusive", time.Date(2026, 12, 16, 8, 0, 0, 0, loc), false},
		{"UTC converted to CST active", time.Date(2026, 12, 15, 15, 30, 0, 0, time.UTC), true},
		{"UTC converted to CST inactive", time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC), false},
	}
	for _, c := range cases {
		if got := InQuietHours(raw, c.at); got != c.want {
			t.Fatalf("%s: InQuietHours=%v, want %v", c.name, got, c.want)
		}
	}
	if InQuietHours("", time.Now()) || InQuietHours("null", time.Now()) {
		t.Fatal("empty/null quiet hours must be disabled")
	}
	sameDay := `{"start":"12:00","end":"14:00","tz":"UTC"}`
	if !InQuietHours(sameDay, time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)) {
		t.Fatal("same-day window start inclusive should be quiet")
	}
	if InQuietHours(sameDay, time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)) {
		t.Fatal("same-day window end should be exclusive")
	}
	if InQuietHours(`{"start":"bad","end":"08:00","tz":"UTC"}`, time.Now()) {
		t.Fatal("malformed quiet hours must not silence notifications")
	}
}
