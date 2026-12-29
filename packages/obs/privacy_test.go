package obs

import "testing"

func TestMaskEmail(t *testing.T) {
	cases := map[string]string{
		"alice@example.com": "a***@example.com",
		"a@example.com":     "*@example.com",
		"":                  "***",
		"not-an-email":      "***",
		"@example.com":      "***",
		"alice@":            "***",
		"a b@example.com":   "***",
	}
	for in, want := range cases {
		if got := MaskEmail(in); got != want {
			t.Errorf("MaskEmail(%q)=%q, want %q", in, got, want)
		}
	}
}
