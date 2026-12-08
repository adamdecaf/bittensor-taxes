package ledger

import (
	"sort"
	"strconv"
)

// Summary aggregates a Result for one tax year.
type Summary struct {
	Year int

	IncomeInvestmentUSD float64 // Schedule 1 other income
	IncomeBusinessUSD   float64 // Schedule C gross
	IncomeDeferredUSD   float64 // --defer-until-sale illustration only
	ExpensesUSD         float64 // Schedule C expenses
	ShortTermGain       float64 // net
	LongTermGain        float64 // net
	ProceedsUSD         float64
	BasisUSD            float64

	ByLabel map[string]*LabelSummary
}

// LabelSummary is per-wallet detail.
type LabelSummary struct {
	Label         string
	Business      bool
	IncomeUSD     float64
	ExpensesUSD   float64
	ShortTermGain float64
	LongTermGain  float64
	Disposals     int
}

func inYear(day string, year int) bool {
	return len(day) >= 4 && day[:4] == strconv.Itoa(year)
}

// Summarize filters the result to one tax year.
func (r *Result) Summarize(year int) Summary {
	s := Summary{Year: year, ByLabel: map[string]*LabelSummary{}}
	get := func(label string) *LabelSummary {
		if s.ByLabel[label] == nil {
			s.ByLabel[label] = &LabelSummary{Label: label}
		}
		return s.ByLabel[label]
	}
	for _, in := range r.Income {
		if !inYear(in.Date, year) {
			continue
		}
		ls := get(in.Label)
		ls.Business = ls.Business || in.Business
		switch {
		case in.Deferred:
			s.IncomeDeferredUSD += in.USD
		case in.Business:
			s.IncomeBusinessUSD += in.USD
			ls.IncomeUSD += in.USD
		default:
			s.IncomeInvestmentUSD += in.USD
			ls.IncomeUSD += in.USD
		}
	}
	for _, e := range r.Expenses {
		if inYear(e.Date, year) {
			s.ExpensesUSD += e.USD
			ls := get(e.Label)
			ls.Business = true
			ls.ExpensesUSD += e.USD
		}
	}
	for _, d := range r.DisposalsIn(year) {
		ls := get(d.Label)
		ls.Disposals++
		s.ProceedsUSD += d.ProceedsUSD
		s.BasisUSD += d.BasisUSD
		if d.LongTerm {
			s.LongTermGain += d.Gain()
			ls.LongTermGain += d.Gain()
		} else {
			s.ShortTermGain += d.Gain()
			ls.ShortTermGain += d.Gain()
		}
	}
	return s
}

// DisposalsIn returns disposals whose sale day is in year.
func (r *Result) DisposalsIn(year int) []Disposal {
	var out []Disposal
	for _, d := range r.Disposals {
		if inYear(d.Sold, year) {
			out = append(out, d)
		}
	}
	return out
}

// IncomeIn returns income rows in year.
func (r *Result) IncomeIn(year int) []Income {
	var out []Income
	for _, in := range r.Income {
		if inYear(in.Date, year) {
			out = append(out, in)
		}
	}
	return out
}

// HarvestCandidate aggregates open lots of one (label, token) that are
// underwater at the latest known price.
type HarvestCandidate struct {
	Label        string
	Token        string
	Qty          int64
	BasisUSD     float64
	ValueUSD     float64
	LossUSD      float64 // negative
	ShortTermQty int64
	LongTermQty  int64
	PriceUSD     float64
	PriceDay     string
}

// Harvest lists underwater lots as of asOf, using LatestPrice (TAO falls back
// to taoPrice when supplied).
func (r *Result) Harvest(asOf string, taoPrice func() (string, float64)) []HarvestCandidate {
	m := map[string]*HarvestCandidate{}
	for _, lot := range r.OpenLots {
		if len(lot.Token) > 3 && lot.Token[:3] == "LP:" {
			continue
		}
		p, ok := r.LatestPrice[lot.Token]
		day := r.LatestDay[lot.Token]
		if lot.Token == "TAO" && taoPrice != nil {
			if d, tp := taoPrice(); d >= day && tp > 0 {
				p, day, ok = tp, d, true
			}
		}
		if !ok || p <= 0 {
			continue
		}
		value := float64(lot.Qty) / 1e9 * p
		if value >= lot.BasisUSD {
			continue
		}
		k := key(lot.Label, lot.Token)
		h := m[k]
		if h == nil {
			h = &HarvestCandidate{Label: lot.Label, Token: lot.Token, PriceUSD: p, PriceDay: day}
			m[k] = h
		}
		h.Qty += lot.Qty
		h.BasisUSD += lot.BasisUSD
		h.ValueUSD += value
		if LongTerm(lot.Acquired, asOf) {
			h.LongTermQty += lot.Qty
		} else {
			h.ShortTermQty += lot.Qty
		}
	}
	out := make([]HarvestCandidate, 0, len(m))
	for _, h := range m {
		h.LossUSD = h.ValueUSD - h.BasisUSD
		out = append(out, *h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LossUSD < out[j].LossUSD })
	return out
}
