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

func TestMaskPhone(t *testing.T) {
	cases := map[string]string{
		"13812345678":    "138****5678",
		"+8613812345678": "+86****5678",
		"123456":         "***",
		"":               "***",
		" 13900001111":   "139****1111",
	}
	for in, want := range cases {
		if got := MaskPhone(in); got != want {
			t.Errorf("MaskPhone(%q)=%q, want %q", in, got, want)
		}
	}
}

func TestMaskRecipient(t *testing.T) {
	if got := MaskRecipient("user@example.com"); got != "u***@example.com" {
		t.Fatalf("email recipient=%q", got)
	}
	if got := MaskRecipient("13812345678"); got != "138****5678" {
		t.Fatalf("phone recipient=%q", got)
	}
}
