package domain

import (
	"math"
	"testing"
)

func TestTickValidate(t *testing.T) {
	tk := &Tick{Market: MarketAShare, Symbol: " 600000 ", LastPrice: 10.5}
	if err := tk.Validate(); err != nil {
		t.Fatalf("valid tick rejected: %v", err)
	}
	if tk.Symbol != "600000" {
		t.Fatalf("symbol should be normalized, got %q", tk.Symbol)
	}
	if tk.TimestampMS <= 0 {
		t.Fatal("timestamp should be defaulted")
	}
	if tk.Key() != "A_SHARE:600000" {
		t.Fatalf("unexpected key: %s", tk.Key())
	}
}

func TestTickValidateRejects(t *testing.T) {
	if err := (&Tick{Symbol: "600000"}).Validate(); err == nil {
		t.Fatal("zero price should be rejected")
	}
	if err := (&Tick{LastPrice: 1}).Validate(); err == nil {
		t.Fatal("empty symbol should be rejected")
	}
}

func TestTickValidateRejectsNonFiniteAndInvalidMarket(t *testing.T) {
	base := func() *Tick {
		return &Tick{
			Market:      MarketAShare,
			Symbol:      "600000",
			LastPrice:   10,
			Open:        9.8,
			High:        10.2,
			Low:         9.7,
			PreClose:    9.9,
			Volume:      1000,
			Amount:      10000,
			TimestampMS: 1,
		}
	}
	for name, mutate := range map[string]func(*Tick){
		"last_price NaN": func(tk *Tick) { tk.LastPrice = math.NaN() },
		"open +Inf":      func(tk *Tick) { tk.Open = math.Inf(1) },
		"high -Inf":      func(tk *Tick) { tk.High = math.Inf(-1) },
		"low NaN":        func(tk *Tick) { tk.Low = math.NaN() },
		"pre_close NaN":  func(tk *Tick) { tk.PreClose = math.NaN() },
		"volume +Inf":    func(tk *Tick) { tk.Volume = math.Inf(1) },
		"amount NaN":     func(tk *Tick) { tk.Amount = math.NaN() },
		"invalid market": func(tk *Tick) { tk.Market = Market(99) },
	} {
		tk := base()
		mutate(tk)
		if err := tk.Validate(); err == nil {
			t.Errorf("%s: expected Validate error", name)
		}
	}
	if err := base().Validate(); err != nil {
		t.Fatalf("valid baseline tick rejected: %v", err)
	}
}

func TestParseAndFormatMarket(t *testing.T) {
	cases := map[Market]string{
		MarketAShare: "A_SHARE",
		MarketHK:     "HK",
		MarketUS:     "US",
		MarketCrypto: "CRYPTO",
		Market(99):   "UNKNOWN",
	}
	for m, want := range cases {
		if got := m.String(); got != want {
			t.Fatalf("Market(%d).String()=%q want %q", m, got, want)
		}
	}
	if m, err := ParseMarket("a_share"); err != nil || m != MarketAShare {
		t.Fatalf("ParseMarket a_share: %v %v", m, err)
	}
	if _, err := ParseMarket("NOPE"); err == nil {
		t.Fatal("unknown market should error")
	}
}
