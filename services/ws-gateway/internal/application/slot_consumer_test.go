package application

import "testing"

func TestRuleFromEventID(t *testing.T) {
	u5 := "01900000-0000-7000-8000-000000000005"
	u123 := "01900000-0000-7000-8000-0000000000123"
	cases := []struct {
		in   string
		want string
	}{
		{"r" + u5 + "-v1-w100", u5},
		{"r" + u123 + "-v999-w1", u123},
		{"", ""},
		{"bad", ""},
		{"r-x", ""},
	}
	for _, c := range cases {
		if got := ruleFromEventID(c.in); got != c.want {
			t.Errorf("ruleFromEventID(%q)=%q want %q", c.in, got, c.want)
		}
	}
}
