package estimate

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const snap = `{
  "timestamp": "2026-01-11T15:00:00.000Z",
  "created_on_date": "2025-06-01",
  "balance_free": "1000000000",
  "balance_staked_root": "100000000000",
  "balance_staked_root_24hr_ago": "99900000000",
  "alpha_balances": [
    {"netuid": 8, "balance": "60000000000", "balance_as_tao": "6000000000"},
    {"netuid": 8, "balance": "40000000000", "balance_as_tao": "4000000000"},
    {"netuid": 9, "balance": "50000000000", "balance_as_tao": "5000000000"}
  ],
  "alpha_balances_24hr_ago": [
    {"netuid": 8, "balance": "99000000000", "balance_as_tao": "9900000000"},
    {"netuid": 9, "balance": "40000000000", "balance_as_tao": "4000000000"}
  ]
}`

func TestEstimate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "coldkey-a.json")
	if err := os.WriteFile(p, []byte(snap), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSnapshot(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Netuids(); len(got) != 2 || got[0] != 8 || got[1] != 9 {
		t.Fatalf("%v", got)
	}
	flat := func(time.Time) (float64, bool) { return 100, true }
	ps, err := Estimate("coldkey-a", s, 2026, flat)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 3 || ps[0].Token != "TAO" || ps[1].Token != "SN8" || ps[2].Token != "SN9" {
		t.Fatalf("%+v", ps)
	}
	// Root: r = 0.1/99.9, 10 days in 2026 (Jan 1..10) before snapshot day Jan 11.
	r := 0.1 / 99.9
	want := 100 - 100/math.Pow(1+r, 10)
	if math.Abs(ps[0].IncomeQty-want) > 1e-9 || ps[0].Days != 10 {
		t.Fatalf("root %+v want %v", ps[0], want)
	}
	if math.Abs(ps[0].IncomeUSD-want*100) > 1e-6 {
		t.Fatalf("usd %v", ps[0].IncomeUSD)
	}
	// SN8: 100 alpha vs 99 → r ~1.0101% > 1%: treated as stake change.
	if ps[1].DailyRate != 0 || len(ps[1].Flags) == 0 {
		t.Fatalf("%+v", ps[1])
	}
	// SN8 ratio 0.1 TAO per alpha.
	if math.Abs(ps[1].PriceTAO-0.1) > 1e-12 {
		t.Fatal(ps[1].PriceTAO)
	}
	if ps[0].ProjectedQty <= 0 {
		t.Fatal("projection")
	}
}
