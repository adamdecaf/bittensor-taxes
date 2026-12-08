package pricehistory

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestPriceKnownDay(t *testing.T) {
	got, ok := Price(time.Date(2025, time.December, 25, 0, 0, 0, 0, time.UTC))
	if !ok || math.Abs(218.58-got) >= 0.01 {
		t.Fatalf("got %.4f ok=%v", got, ok)
	}
	// Non-midnight time on the same UTC day returns the same price.
	got2, ok := Price(time.Date(2025, time.December, 25, 18, 30, 0, 0, time.UTC))
	if !ok || got2 != got {
		t.Fatalf("got %.4f ok=%v", got2, ok)
	}
}

func TestPriceMissingDay(t *testing.T) {
	if p, ok := Price(time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)); ok || p != 0 {
		t.Fatalf("expected (0,false), got (%v,%v)", p, ok)
	}
	if p := DailyAveragePrice(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)); p != 0 {
		t.Fatalf("expected 0, got %v", p)
	}
}

func TestRangeRefreshed(t *testing.T) {
	first, last := Range()
	if first != "2023-03-03" {
		t.Errorf("first=%s", first)
	}
	if last < "2026-12-08" {
		t.Errorf("last=%s, want >= 2026-12-08", last)
	}
	// Every day in 2026 through 2026-12-08 is present.
	for d := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC); !d.After(time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)); d = d.AddDate(0, 0, 1) {
		if _, ok := Price(d); !ok {
			t.Fatalf("missing %s", d.Format("2006-01-02"))
		}
	}
}

func TestParseLayoutAndPrecision(t *testing.T) {
	in := "snapped_at,price,market_cap,total_volume\n" +
		"2024-05-06 00:00:00 UTC,123.456789012345,0,0\n" +
		"2024-05-07 13:45:59 UTC,1.5,0,0\n"
	m, err := parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if m["2024-05-06"] != 123.456789012345 {
		t.Errorf("precision lost: %v", m["2024-05-06"])
	}
	if m["2024-05-07"] != 1.5 {
		t.Errorf("got %v", m["2024-05-07"])
	}
	if _, err := parse(strings.NewReader("2024-05-06 25:00:00 UTC,1,0,0\n")); err == nil {
		t.Error("expected error for bad hour")
	}
}

func TestPriceOnOrBefore(t *testing.T) {
	p, used, ok := PriceOnOrBefore("2030-01-01", 2000)
	_, last := Range()
	if !ok || used != last || p <= 0 {
		t.Fatalf("p=%v used=%s ok=%v", p, used, ok)
	}
	if _, _, ok := PriceOnOrBefore("2030-01-01", 1); ok {
		t.Fatal("expected miss")
	}
}
