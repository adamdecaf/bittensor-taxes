package taostats

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Nano is the number of base units per whole TAO or alpha (1 TAO = 1e9 rao).
const Nano = 1_000_000_000

// Row is one Taostats tax-report row. The coldkey column is deliberately not
// kept; callers attach a wallet label instead.
type Row struct {
	Label       string
	Token       string // "TAO" or "SNn"
	Block       int64
	Time        time.Time // UTC
	Date        string    // YYYY-MM-DD (UTC)
	Type        string    // transaction_type; "" for balance/income rows
	Debit       int64     // nano units
	Credit      int64     // nano units
	ExtrinsicID string
	Additional  string

	TotalBalance int64
	HasBalance   bool

	PriceUSD    float64 // token price in USD
	HasPriceUSD bool
	PriceTAO    float64 // token price in TAO
	HasPriceTAO bool

	DailyIncome    int64 // nano units
	DailyIncomeUSD float64
	HasIncome      bool
	HasIncomeUSD   bool
}

// ParseNano parses a decimal token amount ("1.5", "-0.00005", "1e-5") into
// nano units, rounding half away from zero at 1e-9.
func ParseNano(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "null") {
		return 0, nil
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return 0, fmt.Errorf("bad amount %q", s)
	}
	r.Mul(r, new(big.Rat).SetInt64(Nano))
	num, den := r.Num(), r.Denom()
	q, m := new(big.Int).QuoRem(num, den, new(big.Int))
	// round half away from zero
	m2 := new(big.Int).Abs(m)
	m2.Mul(m2, big.NewInt(2))
	if m2.Cmp(den) >= 0 {
		if num.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	if !q.IsInt64() {
		return 0, fmt.Errorf("amount out of range %q", s)
	}
	return q.Int64(), nil
}

// FormatNano renders nano units as a decimal string with 9 places.
func FormatNano(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d.%09d", n/Nano, n%Nano)
	if neg {
		s = "-" + s
	}
	return s
}

// normKey maps "Daily income USD" and "daily_income_usd" to the same key.
func normKey(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	k = strings.ReplaceAll(k, " ", "_")
	k = strings.ReplaceAll(k, "-", "_")
	return k
}

func rowFromMap(m map[string]string, label string) (Row, error) {
	var r Row
	var err error
	r.Label = label
	r.Token = strings.TrimSpace(m["token"])
	r.Type = strings.TrimSpace(m["transaction_type"])
	if strings.EqualFold(r.Type, "null") {
		r.Type = ""
	}
	r.ExtrinsicID = strings.TrimSpace(m["extrinsic_id"])
	r.Additional = strings.TrimSpace(m["additional_data"])
	if v := strings.TrimSpace(m["block_number"]); v != "" {
		r.Block, _ = strconv.ParseInt(v, 10, 64) // non-numeric placeholders are ignored
	}
	if ts := strings.TrimSpace(m["timestamp"]); ts != "" {
		t, perr := time.Parse(time.RFC3339Nano, ts)
		if perr != nil {
			t, perr = time.Parse("2006-01-02 15:04:05", ts)
		}
		if perr != nil {
			return r, fmt.Errorf("bad timestamp %q", ts)
		}
		r.Time = t.UTC()
	}
	if d := strings.TrimSpace(m["date"]); d != "" && !strings.EqualFold(d, "null") {
		if len(d) >= 10 {
			d = d[:10]
		}
		if _, perr := time.Parse("2006-01-02", d); perr != nil {
			return r, fmt.Errorf("bad date %q", d)
		}
		r.Date = d
	}
	if r.Date == "" && !r.Time.IsZero() {
		r.Date = r.Time.Format("2006-01-02")
	}
	if r.Time.IsZero() && r.Date != "" {
		t, _ := time.Parse("2006-01-02", r.Date)
		r.Time = t.Add(24*time.Hour - time.Second)
	}
	if r.Date == "" {
		return r, errors.New("row has no timestamp or date")
	}
	if r.Debit, err = ParseNano(m["debit_amount"]); err != nil {
		return r, err
	}
	if r.Credit, err = ParseNano(m["credit_amount"]); err != nil {
		return r, err
	}
	if v := m["total_balance"]; present(v) {
		if r.TotalBalance, err = ParseNano(v); err != nil {
			return r, err
		}
		r.HasBalance = true
	}
	if r.PriceUSD, r.HasPriceUSD, err = optFloat(m["token_price_in_usd"]); err != nil {
		return r, err
	}
	if r.PriceTAO, r.HasPriceTAO, err = optFloat(m["token_price_in_tao"]); err != nil {
		return r, err
	}
	if v := m["daily_income"]; present(v) {
		if r.DailyIncome, err = ParseNano(v); err != nil {
			return r, err
		}
		r.HasIncome = true
	}
	if r.DailyIncomeUSD, r.HasIncomeUSD, err = optFloat(m["daily_income_usd"]); err != nil {
		return r, err
	}
	return r, nil
}

func present(v string) bool {
	v = strings.TrimSpace(v)
	return v != "" && !strings.EqualFold(v, "null")
}

func optFloat(v string) (float64, bool, error) {
	if !present(v) {
		return 0, false, nil
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return 0, false, fmt.Errorf("bad number %q", v)
	}
	return f, true, nil
}

// ParseCSV parses a Taostats tax-report CSV export.
func ParseCSV(r io.Reader, label string) ([]Row, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	hdr, err := cr.Read()
	if errors.Is(err, io.EOF) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for i := range hdr {
		hdr[i] = normKey(strings.TrimPrefix(hdr[i], "\xef\xbb\xbf"))
	}
	var out []Row
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		m := make(map[string]string, len(hdr))
		for i, v := range rec {
			if i < len(hdr) {
				m[hdr[i]] = v
			}
		}
		row, err := rowFromMap(m, label)
		if err != nil {
			return nil, fmt.Errorf("csv line %d: %w", line, err)
		}
		out = append(out, row)
	}
	sortRows(out)
	return out, nil
}

// ParseJSON parses a /v1/tax/report JSON body: {"pagination":..,"data":[..]}
// or a bare array. Values may be strings, numbers or null.
func ParseJSON(b []byte, label string) ([]Row, error) {
	b = bytes.TrimSpace(b)
	var items []map[string]json.RawMessage
	if len(b) > 0 && b[0] == '[' {
		if err := json.Unmarshal(b, &items); err != nil {
			return nil, err
		}
	} else {
		var w struct {
			Data []map[string]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(b, &w); err != nil {
			return nil, err
		}
		items = w.Data
	}
	out := make([]Row, 0, len(items))
	for i, it := range items {
		m := make(map[string]string, len(it))
		for k, raw := range it {
			m[normKey(k)] = rawString(raw)
		}
		row, err := rowFromMap(m, label)
		if err != nil {
			return nil, fmt.Errorf("json item %d: %w", i, err)
		}
		out = append(out, row)
	}
	sortRows(out)
	return out, nil
}

func rawString(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
	}
	if raw[0] == '{' || raw[0] == '[' {
		return string(raw)
	}
	return string(raw) // number or bool, verbatim (keeps full precision)
}

func sortRows(rs []Row) {
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].Time.Before(rs[j].Time) })
}
