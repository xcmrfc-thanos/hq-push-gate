package wsproto

import (
	"encoding/json"
	"testing"
)

func TestEncodeServerMsg(t *testing.T) {
	raw, err := Encode(TypeQuote, []QuotePush{{Symbol: "A_SHARE:600000", Last: 10, Pct: 1.5, Vol: 100, TS: 1}})
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Type string      `json:"type"`
		Data []QuotePush `json:"data"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode encoded frame: %v (raw=%s)", err, raw)
	}
	if m.Type != TypeQuote || len(m.Data) != 1 || m.Data[0].Symbol != "A_SHARE:600000" {
		t.Fatalf("unexpected encoded frame: %s", raw)
	}
}

func TestEncodePongOmitsData(t *testing.T) {
	raw, err := Encode(TypePong, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"type":"pong"}` {
		t.Fatalf("pong frame=%s, want {\"type\":\"pong\"}", raw)
	}
}
