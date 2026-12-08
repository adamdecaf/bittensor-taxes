// Package estimate produces an ESTIMATE of staking income when no Taostats
// API key is available. It reads a saved account snapshot (current balances
// plus 24h-ago balances), derives a daily growth rate per position, and
// back-solves the starting balance: start = A / (1+r)^days. Each day's
// reward is valued at the current alpha/TAO ratio times that day's TAO/USD.
//
// This is a lower bound and is wrong whenever stake was added, removed or
// moved during the year. Disposals and basis cannot be computed this way.
package estimate

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"time"
)

// Snapshot is the subset of a Taostats account JSON that we read. Address
// fields are ignored.
type Snapshot struct {
	Timestamp          string         `json:"timestamp"`
	CreatedOnDate      string         `json:"created_on_date"`
	BalanceFree        string         `json:"balance_free"`
	BalanceStakedRoot  string         `json:"balance_staked_root"`
	BalanceRoot24hAgo  string         `json:"balance_staked_root_24hr_ago"`
	AlphaBalances      []AlphaBalance `json:"alpha_balances"`
	AlphaBalances24hAg []AlphaBalance `json:"alpha_balances_24hr_ago"`
}

// AlphaBalance is one hotkey/netuid position in rao.
type AlphaBalance struct {
	Netuid       int    `json:"netuid"`
	Balance      string `json:"balance"`
	BalanceAsTAO string `json:"balance_as_tao"`
}

// LoadSnapshot reads a saved snapshot JSON file.
func LoadSnapshot(path string) (*Snapshot, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", path, err)
	}
	if _, err := s.Day(); err != nil {
		return nil, err
	}
	return &s, nil
}

// Day returns the snapshot's UTC day.
func (s *Snapshot) Day() (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s.Timestamp)
	if err != nil {
		return time.Time{}, fmt.Errorf("snapshot timestamp %q: %w", s.Timestamp, err)
	}
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), nil
}

// Netuids returns the subnets held in the snapshot (excluding root).
func (s *Snapshot) Netuids() []int {
	set := map[int]bool{}
	for _, a := range s.AlphaBalances {
		if a.Netuid != 0 && rao(a.Balance) > 0 {
			set[a.Netuid] = true
		}
	}
	out := make([]int, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

func rao(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return v / 1e9
}

// Position is one estimated income stream.
type Position struct {
	Label        string
	Token        string // "TAO" (root) or "SNn"
	Balance      float64
	PriceTAO     float64 // alpha/TAO ratio at snapshot (1 for root)
	DailyRate    float64
	APY          float64
	Days         int
	IncomeQty    float64 // in-year, through snapshot day
	IncomeUSD    float64
	ProjectedQty float64 // snapshot day through Dec 31 at the same rate
	ProjectedUSD float64 // valued at the snapshot-day TAO price
	Flags        []string
}

// MaxDailyRate above which a 24h change is assumed to be a stake change.
const MaxDailyRate = 0.01

// Estimate computes positions for one wallet snapshot and tax year.
// taoUSD returns USD per TAO on a day (with fallback to nearby days).
func Estimate(label string, s *Snapshot, year int, taoUSD func(day time.Time) (float64, bool)) ([]Position, error) {
	snapDay, err := s.Day()
	if err != nil {
		return nil, err
	}
	yStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	yEnd := time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC)
	start := yStart
	if c, err := time.Parse("2006-01-02", s.CreatedOnDate); err == nil && c.After(start) {
		start = c
	}

	type pos struct {
		tok       string
		now, prev float64
		ratio     float64
		prevKnown bool
	}
	var ps []pos
	if root := rao(s.BalanceStakedRoot); root > 0 {
		ps = append(ps, pos{tok: "TAO", now: root, prev: rao(s.BalanceRoot24hAgo), ratio: 1, prevKnown: s.BalanceRoot24hAgo != ""})
	}
	type agg struct{ bal, tao, prev float64 }
	now := map[int]*agg{}
	for _, a := range s.AlphaBalances {
		if a.Netuid == 0 {
			continue
		}
		if now[a.Netuid] == nil {
			now[a.Netuid] = &agg{}
		}
		now[a.Netuid].bal += rao(a.Balance)
		now[a.Netuid].tao += rao(a.BalanceAsTAO)
	}
	prevSeen := map[int]bool{}
	for _, a := range s.AlphaBalances24hAg {
		if g := now[a.Netuid]; g != nil {
			g.prev += rao(a.Balance)
			prevSeen[a.Netuid] = true
		}
	}
	nets := make([]int, 0, len(now))
	for n := range now {
		nets = append(nets, n)
	}
	sort.Ints(nets)
	for _, n := range nets {
		g := now[n]
		if g.bal <= 0 {
			continue
		}
		ps = append(ps, pos{tok: fmt.Sprintf("SN%d", n), now: g.bal, prev: g.prev, ratio: g.tao / g.bal, prevKnown: prevSeen[n]})
	}

	var out []Position
	for _, p := range ps {
		pp := Position{Label: label, Token: p.tok, Balance: p.now, PriceTAO: p.ratio}
		var r float64
		switch {
		case !p.prevKnown || p.prev <= 0:
			pp.Flags = append(pp.Flags, "no 24h-ago balance; rate 0")
		case p.now < p.prev:
			pp.Flags = append(pp.Flags, "balance fell in 24h (unstake?); rate 0")
		default:
			r = (p.now - p.prev) / p.prev
			if r > MaxDailyRate {
				pp.Flags = append(pp.Flags, fmt.Sprintf("24h growth %.2f%% looks like a stake change; rate 0", r*100))
				r = 0
			}
		}
		pp.DailyRate = r
		pp.APY = (math.Pow(1+r, 365) - 1) * 100
		n := int(snapDay.Sub(start).Hours() / 24)
		if n < 0 {
			n = 0
		}
		pp.Days = n
		for k := 0; k < n; k++ {
			day := start.AddDate(0, 0, k)
			if day.Before(yStart) || day.After(yEnd) {
				continue
			}
			reward := p.now / math.Pow(1+r, float64(n-k)) * r
			pp.IncomeQty += reward
			if px, ok := taoUSD(day); ok {
				pp.IncomeUSD += reward * p.ratio * px
			} else {
				pp.Flags = append(pp.Flags, "missing TAO price "+day.Format("2006-01-02"))
			}
		}
		if !snapDay.After(yEnd) {
			px, _ := taoUSD(snapDay)
			bal := p.now
			for d := snapDay; !d.After(yEnd); d = d.AddDate(0, 0, 1) {
				rew := bal * r
				pp.ProjectedQty += rew
				bal += rew
			}
			pp.ProjectedUSD = pp.ProjectedQty * p.ratio * px
		}
		out = append(out, pp)
	}
	return out, nil
}
