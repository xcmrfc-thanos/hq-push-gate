package repository

import (
	"testing"
	"time"
)

func TestParseUserVipValue(t *testing.T) {
	cases := []struct {
		in     string
		plan   string
		expire int64
		ok     bool
	}{
		{"vip1|1788850000", "vip1", 1788850000, true},
		{"free|", "free", 0, true},
		{"free", "free", 0, true},
		{"vip2|0", "vip2", 0, true},
		{"|123", "", 0, false},     // 空套餐
		{"", "", 0, false},         // 空串
		{"vip1|abc", "", 0, false}, // expire 非数字
	}
	for _, c := range cases {
		plan, exp, ok := ParseUserVipValue(c.in)
		if ok != c.ok || plan != c.plan || exp != c.expire {
			t.Errorf("ParseUserVipValue(%q) = (%q,%d,%v) want (%q,%d,%v)",
				c.in, plan, exp, ok, c.plan, c.expire, c.ok)
		}
	}
}

func TestResolveUserVipPlanExpiredTreatedAsFree(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	if pt, ok := resolveUserVipPlan("vip2|1799999999", now); !ok || pt != "free" {
		t.Fatalf("expired vip2 = (%q,%v), want (free,true)", pt, ok)
	}
	if pt, ok := resolveUserVipPlan("vip2|1800000001", now); !ok || pt != "vip2" {
		t.Fatalf("active vip2 = (%q,%v), want (vip2,true)", pt, ok)
	}
	if pt, ok := resolveUserVipPlan("free|0", now); !ok || pt != "free" {
		t.Fatalf("tombstone free|0 = (%q,%v), want (free,true)", pt, ok)
	}
	if _, ok := resolveUserVipPlan("|123", now); ok {
		t.Fatal("malformed value must not resolve")
	}
}
