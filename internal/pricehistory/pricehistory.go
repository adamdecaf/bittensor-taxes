// Package pricehistory provides daily TAO/USD prices from an embedded
// CoinGecko-style CSV (snapped_at,price,market_cap,total_volume).
//
// Rows through 2026-01-10 come from the CoinGecko historical_data export
// (https://www.coingecko.com/en/coins/bittensor/historical_data). Rows from
// 2026-01-11 through 2026-12-08 come from the CoinGecko market_chart API
// (365-day public window, fetched 2026-12-08). Midnight UTC points are
// assigned to the previous UTC day so they match CoinGecko historical_data
// Close dates; the last intraday point is stored as 2026-12-08 (partial day).
// These prices feed estimate mode, harvest marks, and fallbacks. Exact-mode
// income uses Taostats USD, not this table.
package pricehistory

import (
	"embed"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed tao-usd-max.csv
var files embed.FS

const (
	snappedLayout = "2006-01-02 15:04:05 MST"
	dayLayout     = "2006-01-02"
)

var (
	daily    map[string]float64
	lastDay  string
	firstDay string
)

func init() {
	fd, err := files.Open("tao-usd-max.csv")
	if err != nil {
		panic(err)
	}
	defer fd.Close()
	m, err := parse(fd)
	if err != nil {
		panic(err)
	}
	daily = m
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		firstDay, lastDay = keys[0], keys[len(keys)-1]
	}
}

func parse(r io.Reader) (map[string]float64, error) {
	out := make(map[string]float64)
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	for line := 1; ; line++ {
		row, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(row) < 2 || strings.EqualFold(strings.TrimSpace(row[0]), "snapped_at") {
			continue
		}
		when, err := time.Parse(snappedLayout, strings.TrimSpace(row[0]))
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		price, err := strconv.ParseFloat(strings.TrimSpace(row[1]), 64)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		out[when.UTC().Format(dayLayout)] = price
	}
	return out, nil
}

// Price returns the TAO/USD price for the UTC day containing when.
// ok is false if the day is not in the dataset.
func Price(when time.Time) (float64, bool) {
	p, ok := daily[when.UTC().Format(dayLayout)]
	return p, ok
}

// PriceOn is Price keyed by a YYYY-MM-DD string.
func PriceOn(day string) (float64, bool) {
	p, ok := daily[day]
	return p, ok
}

// PriceOnOrBefore returns the price for day, or the closest earlier day
// within maxBack days. The returned string is the day actually used.
func PriceOnOrBefore(day string, maxBack int) (float64, string, bool) {
	t, err := time.Parse(dayLayout, day)
	if err != nil {
		return 0, "", false
	}
	for i := 0; i <= maxBack; i++ {
		d := t.AddDate(0, 0, -i).Format(dayLayout)
		if p, ok := daily[d]; ok {
			return p, d, true
		}
	}
	return 0, "", false
}

// DailyAveragePrice is kept for compatibility. It returns 0 for missing days.
func DailyAveragePrice(when time.Time) float64 {
	p, _ := Price(when)
	return p
}

// Range returns the first and last day covered by the dataset.
func Range() (first, last string) { return firstDay, lastDay }

// Latest returns the most recent day and its price.
func Latest() (string, float64) { return lastDay, daily[lastDay] }
