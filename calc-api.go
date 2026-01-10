package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/adamdecaf/bittensor-taxes/internal/pricehistory"
)

var (
	flagToken  = flag.String("token", "", "TAO or SN{id}")
	flagStart  = flag.String("start", "2025-01-01", "Start date YYYY-MM-DD")
	flagEnd    = flag.String("end", "2025-12-31", "End date YYYY-MM-DD")
	flagWallet = flag.String("wallet", "", "Cold key / wallet address")
	flagApiKey = flag.String("apikey", "", "Taostats API key (required)")
)

func main() {
	flag.Parse()

	if *flagApiKey == "" {
		fmt.Println("Error: --apikey is required")
		flag.Usage()
		return
	}

	// 1. Fetch data from Taostats
	url := fmt.Sprintf("https://api.taostats.io/api/accounting/tax/v1?token=%s&date_start=%s&date_end=%s&coldkey=%s",
		*flagToken, *flagStart, *flagEnd, *flagWallet)

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		fmt.Printf("Failed to create request: %v\n", err)
		return
	}
	req.Header.Add("Authorization", *flagApiKey)

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Printf("API request failed: %v\n", err)
		return
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		fmt.Printf("Failed to read response: %v\n", err)
		return
	}

	// 2. Parse JSON
	type Transaction struct {
		Timestamp       string `json:"timestamp"`
		TransactionType string `json:"transaction_type"`
		DebitAmount     string `json:"debit_amount"`
		CreditAmount    string `json:"credit_amount"`
		AdditionalData  string `json:"additional_data"`
	}

	var wrapper struct {
		Data []Transaction `json:"data"`
	}
	if err := json.Unmarshal(body, &wrapper); err != nil {
		fmt.Printf("Error parsing JSON: %v\n", err)
		return
	}

	// 3. Per-subnet statistics
	type SubnetStats struct {
		NetTAO       float64
		NetUSD       float64
		StakeCount   int
		UnstakeCount int
	}

	subnets := make(map[string]*SubnetStats)

	for _, tx := range wrapper.Data {
		if tx.TransactionType != "token_swap" {
			continue
		}

		subnet := strings.TrimSpace(tx.AdditionalData)
		if subnet == "" || !strings.HasPrefix(subnet, "SN") {
			continue
		}

		// Parse timestamp → date only
		t, err := time.Parse(time.RFC3339, tx.Timestamp)
		if err != nil {
			fmt.Printf("Bad timestamp %q: %v\n", tx.Timestamp, err)
			continue
		}
		day := t.Truncate(24 * time.Hour) // beginning of day

		// Get daily average USD price for this day
		usdPerTAO := pricehistory.DailyAveragePrice(day)
		if usdPerTAO <= 0 {
			fmt.Printf("No price for %s on %s - skipping\n", subnet, day.Format("2006-01-02"))
			continue
		}

		stats, exists := subnets[subnet]
		if !exists {
			stats = &SubnetStats{}
			subnets[subnet] = stats
		}

		// Stake: TAO spent (credit amount)
		if tx.CreditAmount != "" && tx.CreditAmount != "null" {
			taoSpent, _ := strconv.ParseFloat(tx.CreditAmount, 64)
			if taoSpent > 0 {
				stats.NetTAO += taoSpent
				stats.NetUSD += taoSpent * usdPerTAO // cost basis in USD
				stats.StakeCount++
			}
		}

		// Unstake: TAO received (debit amount)
		if tx.DebitAmount != "" && tx.DebitAmount != "null" {
			taoReceived, _ := strconv.ParseFloat(tx.DebitAmount, 64)
			if taoReceived > 0 {
				stats.NetTAO -= taoReceived
				stats.NetUSD -= taoReceived * usdPerTAO // proceeds in USD
				stats.UnstakeCount++
			}
		}
	}

	// 4. Output results
	fmt.Println("Realized Capital Gains/Losses per Subnet (using daily average USD/TAO price)")
	fmt.Println("──────────────────────────────────────────────────────────────────────────")
	fmt.Printf("%-8s %12s %12s %14s %10s\n",
		"Subnet", "Net TAO", "Net USD", "Result", "Tx Count")

	var grandNetTAO, grandNetUSD float64

	for subnet, s := range subnets {
		totalTx := s.StakeCount + s.UnstakeCount
		if totalTx == 0 {
			continue
		}

		result := "GAIN"
		if s.NetUSD < 0 {
			result = "LOSS"
		}

		fmt.Printf("%-8s %12.6f %12.2f %14s %10d\n",
			subnet, s.NetTAO, s.NetUSD, result, totalTx)

		grandNetTAO += s.NetTAO
		grandNetUSD += s.NetUSD
	}

	fmt.Println("\nGrand Totals:")
	fmt.Printf("  Net TAO: %.6f\n", grandNetTAO)
	fmt.Printf("  Net USD: %.2f\n", grandNetUSD)

	if grandNetUSD < -0.01 {
		fmt.Printf("\n→ You have approximately **$%.2f** of realized capital losses (excellent for tax offset!)\n", -grandNetUSD)
	} else if grandNetUSD > 0.01 {
		fmt.Printf("\n→ You have approximately **$%.2f** of realized capital gains\n", grandNetUSD)
	} else {
		fmt.Println("\n→ Net zero realized capital gain/loss across all tracked subnets")
	}
}
