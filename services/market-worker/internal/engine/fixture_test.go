package engine

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type fixtureFile struct {
	Version int           `json:"version"`
	Cases   []fixtureCase `json:"cases"`
}

type fixtureCase struct {
	Name      string          `json:"name"`
	RuleType  string          `json:"ruleType"`
	Input     json.RawMessage `json:"input"`
	Canonical json.RawMessage `json:"canonical"`
}

func loadFixtureCases(t *testing.T, name string) []fixtureCase {
	t.Helper()
	path := filepath.Join("..", "..", "..", "..", "proto", "fixtures", "conditions", name+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	var f fixtureFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("unmarshal fixture %s: %v", path, err)
	}
	if len(f.Cases) == 0 {
		t.Fatalf("fixture %s has no cases", path)
	}
	return f.Cases
}

func decodeUseNumber(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode json %s: %v", string(raw), err)
	}
	return v
}

func jsonEqual(a, b any) bool {
	if fa, okA := numFloat(a); okA {
		fb, okB := numFloat(b)
		return okB && !math.IsNaN(fa) && !math.IsNaN(fb) && fa == fb
	}
	switch va := a.(type) {
	case map[string]any:
		vb, ok := b.(map[string]any)
		if !ok || len(va) != len(vb) {
			return false
		}
		for k, v := range va {
			ov, exists := vb[k]
			if !exists || !jsonEqual(v, ov) {
				return false
			}
		}
		return true
	case []any:
		vb, ok := b.([]any)
		if !ok || len(va) != len(vb) {
			return false
		}
		for i := range va {
			if !jsonEqual(va[i], vb[i]) {
				return false
			}
		}
		return true
	default:
		return a == b
	}
}

func numFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(string(n), 64)
		return f, err == nil
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func TestValidRuleFixturesParity(t *testing.T) {
	cases := loadFixtureCases(t, "valid_rule")
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			parsed, err := ParseCondition(tc.RuleType, string(tc.Input))
			if err != nil {
				t.Fatalf("ParseCondition(%s, %s) failed: %v", tc.RuleType, string(tc.Input), err)
			}
			want := decodeUseNumber(t, tc.Canonical)
			if !jsonEqual(parsed.Canonical, want) {
				gotJSON, _ := parsed.CanonicalJSON()
				t.Fatalf("canonical mismatch for %s:\n got: %s\nwant: %s", tc.Name, gotJSON, string(tc.Canonical))
			}

			rawMap, ok := decodeUseNumber(t, tc.Input).(map[string]any)
			if !ok {
				t.Fatalf("input for %s is not JSON object", tc.Name)
			}
			fromMap, err := ParseConditionMap(tc.RuleType, rawMap, DefaultBoardLimitPolicy)
			if err != nil {
				t.Fatalf("ParseConditionMap(%s) failed: %v", tc.Name, err)
			}
			if !jsonEqual(fromMap.Canonical, want) {
				gotJSON, _ := fromMap.CanonicalJSON()
				t.Fatalf("map canonical mismatch for %s:\n got: %s\nwant: %s", tc.Name, gotJSON, string(tc.Canonical))
			}
		})
	}
}

func TestInvalidRuleFixturesRejected(t *testing.T) {
	cases := loadFixtureCases(t, "invalid_rule")
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			if _, err := ParseCondition(tc.RuleType, string(tc.Input)); err == nil {
				t.Fatalf("expected ParseCondition to reject %s (%s %s)", tc.Name, tc.RuleType, string(tc.Input))
			}
		})
	}
}

func TestParserEdgeCasesParity(t *testing.T) {
	t.Run("pct_change_limit_st", func(t *testing.T) {
		stTrue, err := ParseCondition("PCT_CHANGE", `{"limit":true,"direction":"up","st":true}`)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if stTrue.Canonical["st"] != true || hasKey(stTrue.Canonical, "threshold") {
			t.Fatalf("unexpected canonical: %+v", stTrue.Canonical)
		}
		pcs, ok := stTrue.Spec.(*PctChangeSpec)
		if !ok || !pcs.Limit || !pcs.ST {
			t.Fatalf("unexpected spec: %+v", stTrue.Spec)
		}
		snap := QuoteSnapshot{Last: 10.49, PreClose: 10.0, TsMs: 1}
		if !pcs.Matches(snap, "A_SHARE", "600000") {
			t.Fatal("expected ST limit-up hit at 10.49 on 10.0 preClose")
		}

		stFalse, err := ParseCondition("PCT_CHANGE", `{"limit":true,"direction":"down","threshold":9.8,"st":false}`)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if stVal, exists := stFalse.Canonical["st"]; !exists || stVal != false {
			t.Fatalf("expected st=false preserved, got %+v", stFalse.Canonical)
		}

		for _, bad := range []string{
			`{"limit":true,"direction":"up","st":"true"}`,
			`{"limit":true,"direction":"both","threshold":9.8}`,
			`{"threshold":3,"window_sec":4}`,
			`{"threshold":3,"window_sec":3601}`,
			`{"threshold":3,"window_sec":60.5}`,
		} {
			if _, err := ParseCondition("PCT_CHANGE", bad); err == nil {
				t.Fatalf("expected rejection for %s", bad)
			}
		}
	})

	t.Run("amplitude_and_composite_overlay", func(t *testing.T) {
		for _, bad := range []string{
			`{"indicator":"AMPLITUDE","op":">","threshold":6.5}`,
			`{"indicator":"AMPLITUDE","op":">","value":6.5,"threshold":6.5}`,
			`{"indicator":"AMPLITUDE","op":"<","value":6.5}`,
			`{"indicator":"AMPLITUDE","op":">","value":0}`,
			`{"indicator":"AMPLITUDE","op":">","value":100.1}`,
			`{"indicator":"COMPOSITE","all":[{"type":"AMPLITUDE","op":">","threshold":5}]}`,
			`{"indicator":"PCT_RANGE","low_pct":-5,"high_pct":0,"direction":"up"}`,
			`{"indicator":"PCT_RANGE","low_pct":0,"high_pct":5,"direction":"down"}`,
		} {
			if _, err := ParseCondition("INDICATOR", bad); err == nil {
				t.Fatalf("expected rejection for %s", bad)
			}
		}

		// >10 items in composite group must be rejected.
		items := make([]string, 11)
		for i := range items {
			items[i] = `{"type":"PRICE_ABOVE","threshold":10}`
		}
		over10 := `{"indicator":"COMPOSITE","all":[` + strings.Join(items, ",") + `]}`
		if _, err := ParseCondition("INDICATOR", over10); err == nil {
			t.Fatal("expected rejection for 11-item composite group")
		}

		raw := `{
			"indicator": "COMPOSITE",
			"all": [
				{"type": "AMPLITUDE", "op": ">", "value": 5.5},
				{
					"any": [
						{"type": "LIMIT_UP", "st": true},
						{"type": "LIMIT_UP", "value": 19.8, "st": false},
						{"type": "PCT_CHANGE", "limit": true, "direction": "up", "st": true}
					]
				}
			],
			"once": true,
			"session": "open",
			"expire_at": 1790000000000
		}`
		parsed, err := ParseCondition("INDICATOR", raw)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !parsed.Lifecycle.Once || parsed.Lifecycle.Session != "open" || parsed.Lifecycle.ExpireAtMs != 1790000000000 {
			t.Fatalf("unexpected lifecycle: %+v", parsed.Lifecycle)
		}
		hit := QuoteSnapshot{Last: 10.49, PreClose: 10.0, High: 10.5, Low: 9.9, Volume: 100, Amount: 1e6, TsMs: 1, HasHighLow: true}
		if !parsed.Spec.Matches(hit, "A_SHARE", "600000") {
			t.Fatal("expected composite spec to match")
		}
	})
}
