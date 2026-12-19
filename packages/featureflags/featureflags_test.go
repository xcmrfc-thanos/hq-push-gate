package featureflags

import (
	"strings"
	"testing"
)

func envMap(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestNewLoadsEnvValuesAndDefaults(t *testing.T) {
	s := NewWithLookup("ff", map[string]int{
		"notify_im_dispatch":      100,
		"notify_webhook_dispatch": 100,
		"notify-rollout.percent":  0,
	}, envMap(map[string]string{
		"FF_NOTIFY_IM_DISPATCH":     "off",
		"FF_NOTIFY_ROLLOUT_PERCENT": "35%",
		"FF_UNKNOWN_FLAG":           "on",
	}))
	if got := s.Percent("notify_im_dispatch"); got != 0 {
		t.Fatalf("notify_im_dispatch=%d, want 0", got)
	}
	if got := s.Percent("notify_webhook_dispatch"); got != 100 {
		t.Fatalf("notify_webhook_dispatch default=%d, want 100", got)
	}
	if got := s.Percent("notify-rollout.percent"); got != 35 {
		t.Fatalf("dash/dot name percent=%d, want 35", got)
	}
	if s.Enabled("unknown_flag", "u1") {
		t.Fatal("unknown flag must be disabled")
	}
	if len(s.Errors()) != 0 {
		t.Fatalf("unexpected errors: %v", s.Errors())
	}
}

func TestParsePercentage(t *testing.T) {
	cases := map[string]int{
		"on": 100, "TRUE": 100, "all": 100, "enabled": 100,
		"off": 0, "false": 0, "none": 0, "disabled": 0,
		"0": 0, "1": 1, "50": 50, "100": 100, "25%": 25, " 75 % ": 75,
	}
	for raw, want := range cases {
		got, err := ParsePercentage(raw)
		if err != nil || got != want {
			t.Errorf("ParsePercentage(%q)=(%d,%v), want %d", raw, got, err, want)
		}
	}
	for _, bad := range []string{"maybe", "-1", "101", "101%", "12.5"} {
		if _, err := ParsePercentage(bad); err == nil {
			t.Errorf("ParsePercentage(%q) should fail", bad)
		}
	}
}

func TestInvalidEnvFallsBackAndRecordsError(t *testing.T) {
	s := NewWithLookup("FF", map[string]int{"x": 40}, envMap(map[string]string{"FF_X": "bogus"}))
	if s.Percent("x") != 40 {
		t.Fatalf("fallback percent=%d, want 40", s.Percent("x"))
	}
	errs := s.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "FF_X") {
		t.Fatalf("errors=%v, want FF_X error", errs)
	}
}

func TestHashRolloutBoundariesAndDeterminism(t *testing.T) {
	s := NewWithLookup("FF", map[string]int{"roll": 0}, envMap(map[string]string{"FF_ROLL": "30"}))
	if s.Percent("roll") != 30 {
		t.Fatalf("percent=%d", s.Percent("roll"))
	}
	same := 0
	hit := 0
	const n = 5000
	for i := 0; i < n; i++ {
		uid := "01900000-0000-7000-8000-" + pad(i)
		a := s.Enabled("roll", uid)
		b := s.Enabled("roll", uid)
		if a != b {
			t.Fatalf("rollout not deterministic for %s", uid)
		}
		if a {
			hit++
		}
		if s.Enabled("roll", uid) == s.Enabled("roll", uid) {
			same++
		}
	}
	if same != n {
		t.Fatal("hash not stable")
	}
	ratio := float64(hit) / n
	if ratio < 0.25 || ratio > 0.35 {
		t.Fatalf("30%% rollout hit ratio %.3f out of expected range", ratio)
	}
}

func TestEnabledForcedAndEmptySubject(t *testing.T) {
	on := NewWithLookup("FF", map[string]int{"x": 100}, envMap(nil))
	off := NewWithLookup("FF", map[string]int{"x": 0}, envMap(nil))
	if !on.Enabled("x", "") || off.Enabled("x", "u") {
		t.Fatal("forced 100/0 flags failed")
	}
	half := NewWithLookup("FF", map[string]int{"x": 50}, envMap(nil))
	// 空 subject 仍保持确定性
	v := half.Enabled("x", "")
	for i := 0; i < 10; i++ {
		if half.Enabled("x", "") != v {
			t.Fatal("empty subject should be deterministic")
		}
	}
}

func TestFlagNameSaltsBuckets(t *testing.T) {
	// 同 subject 不同 flag 的桶一般不同，避免所有灰度开关完全重叠
	diff := 0
	for i := 0; i < 50; i++ {
		uid := "u" + pad(i)
		if Bucket("flag_a", uid) != Bucket("flag_b", uid) {
			diff++
		}
	}
	if diff == 0 {
		t.Fatal("expected different buckets across flags")
	}
}

func pad(i int) string {
	const digits = "0123456789"
	b := []byte("000000000000")
	for p := len(b) - 1; p >= 0 && i > 0; p-- {
		b[p] = digits[i%10]
		i /= 10
	}
	return string(b)
}
