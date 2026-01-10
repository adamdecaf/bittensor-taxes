package pricehistory

import (
	"embed"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

var (
	//go:embed tao-usd-max.csv
	files embed.FS

	avgDailyPrice = make(map[string]float64)
)

func init() {
	// Download from https://www.coingecko.com/en/coins/bittensor/historical_data
	fd, err := files.Open("tao-usd-max.csv")
	if err != nil {
		panic(err)
	}
	defer fd.Close()

	r := csv.NewReader(fd)

	for {
		row, err := r.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			panic(err)
		}

		rawTimestamp := string(row[0])
		if strings.EqualFold(rawTimestamp, "snapped_at") {
			continue
		}

		// 2023-03-03 00:00:00 UTC
		when, err := time.Parse("2006-01-02 15:04:03 MST", rawTimestamp)
		if err != nil {
			panic(err)
		}

		amount, err := strconv.ParseFloat(string(row[1]), 32)
		if err != nil {
			panic(err)
		}

		avgDailyPrice[when.UTC().Format("2006-01-02")] = amount
	}
}

func DailyAveragePrice(when time.Time) float64 {
	key := when.UTC().Format("2006-01-02")

	amount, found := avgDailyPrice[key]
	if found {
		return amount
	}
	panic(fmt.Sprintf("%s not found in avgDailyPrice", key))
}
