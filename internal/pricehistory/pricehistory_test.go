package pricehistory

import (
	"math"
	"testing"
	"time"
)

func TestDailyAveragePrice(t *testing.T) {
	when := time.Date(2025, time.December, 25, 0, 0, 0, 0, time.UTC)

	got := DailyAveragePrice(when)
	if math.Abs(218.58-got) >= 0.01 {
		t.Fatalf("got %.2f", got)
	}
}
