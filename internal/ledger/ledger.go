// Package ledger turns Taostats tax-report rows into tax events: ordinary
// income, FIFO lot disposals, own-wallet transfers, expenses and data gaps.
//
// Quantities are int64 nano units (1e9 per TAO or alpha). USD is float64.
// Days are UTC YYYY-MM-DD strings, matching Taostats.
package ledger

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/adamdecaf/bittensor-taxes/internal/taostats"
)

// Options control tax treatment.
type Options struct {
	// Business labels: income is Schedule C, registration burns are expenses.
	Business map[string]bool
	// DTaoStakeAsExchange treats TAO<->alpha swaps as taxable exchanges
	// (default true). When false, basis and holding period carry over.
	DTaoStakeAsExchange bool
	// DeferUntilSale is an illustration of the litigating position: no income
	// at receipt, zero-basis lots. Not the IRS position.
	DeferUntilSale bool
	// ExternalBasis for unmatched transfer_in: "zero" (default) or "fmv".
	ExternalBasis string
	// Overrides set basis for specific unmatched transfer_in rows.
	Overrides []BasisOverride
	// TAOPrice returns USD per TAO for a day; used when rows lack prices.
	TAOPrice func(day string) (float64, bool)
}

// BasisOverride sets basis for an unmatched transfer_in.
type BasisOverride struct {
	Label    string
	Token    string
	Date     string // day the transfer_in arrived
	Qty      int64  // 0 = match any quantity
	BasisUSD float64
	Acquired string // original acquisition day ("" = Date)
	used     bool
}

// Lot is an open tax lot.
type Lot struct {
	Label    string
	Token    string
	Qty      int64
	BasisUSD float64
	Acquired string // YYYY-MM-DD; "" when unknown (treated short-term)
	Source   string
	seq      int
}

// Income is ordinary income recognized on a day.
type Income struct {
	Label    string
	Token    string
	Date     string
	Qty      int64
	USD      float64
	Kind     string // "emission", "liquidity_fees"
	Business bool
	Deferred bool // --defer-until-sale illustration: not recognized
}

// Disposal is one lot piece disposed of (Form 8949 shape).
type Disposal struct {
	Label       string
	Token       string
	Qty         int64
	Acquired    string // "" = unknown
	Sold        string
	ProceedsUSD float64
	BasisUSD    float64
	LongTerm    bool
	Kind        string // swap, fee, burn, dust
	Business    bool
}

// Gain returns proceeds - basis.
func (d Disposal) Gain() float64 { return d.ProceedsUSD - d.BasisUSD }

// Expense is a Schedule C expense (business wallets only).
type Expense struct {
	Label string
	Token string
	Date  string
	Qty   int64
	USD   float64
	Kind  string
}

// Departure is a transfer to an address outside the tracked wallets. It is
// not a sale; lots are exported so a later 1099-DA can be matched.
type Departure struct {
	Label    string
	Token    string
	Date     string
	Qty      int64
	BasisUSD float64
	Lots     []Lot
}

// Gap is a data-quality issue. Hard gaps make results unreliable.
type Gap struct {
	Label  string
	Token  string
	Date   string
	Kind   string
	Detail string
	Hard   bool
}

// Result holds everything derived from the rows, for all dates. Use Summary
// to filter to a tax year.
type Result struct {
	Income      []Income
	Disposals   []Disposal
	Expenses    []Expense
	Departures  []Departure
	OpenLots    []Lot
	Gaps        []Gap
	LatestPrice map[string]float64 // token -> USD
	LatestDay   map[string]string
	Notes       []string
}

// UnknownTypeError lists rows with transaction types the ledger does not
// understand. The Result is still returned but must not be relied on.
type UnknownTypeError struct{ Rows []string }

func (e *UnknownTypeError) Error() string {
	return fmt.Sprintf("unknown transaction types (%d rows):\n  %s", len(e.Rows), strings.Join(e.Rows, "\n  "))
}

const dustTolerance = 1000 // 1e-6 token

var knownTypes = map[string]bool{
	"": true, "token_swap": true, "transfer_in": true, "transfer_out": true,
	"fee": true, "tip": true, "burned_register": true, "subnet_registration_cost": true,
	"liquidity_added": true, "liquidity_removed": true, "liquidity_fees_claimed": true,
	"coldkey_swap": true, "dust_lost": true,
}

// NormToken maps SN0 (root) to TAO; root stake is TAO for tax purposes.
func NormToken(s string) string {
	t := taostats.NormalizeToken(s)
	if t == "SN0" {
		return "TAO"
	}
	return t
}

type ledger struct {
	opts     Options
	lots     map[string][]*Lot // label|token
	seq      int
	res      *Result
	prices   map[string]map[string]float64 // token -> day -> USD
	balances map[string]balance
}

type balance struct {
	day string
	qty int64
}

func key(label, token string) string { return label + "|" + token }

// Process runs all rows (any order, any wallets) through the ledger.
func Process(rows []taostats.Row, opts Options) (*Result, error) {
	if opts.ExternalBasis == "" {
		opts.ExternalBasis = "zero"
	}
	l := &ledger{
		opts:     opts,
		lots:     map[string][]*Lot{},
		res:      &Result{LatestPrice: map[string]float64{}, LatestDay: map[string]string{}},
		prices:   map[string]map[string]float64{},
		balances: map[string]balance{},
	}
	rs := make([]taostats.Row, len(rows))
	copy(rs, rows)
	for i := range rs {
		rs[i].Token = NormToken(rs[i].Token)
		rs[i].Type = strings.ToLower(strings.TrimSpace(rs[i].Type))
	}
	sort.SliceStable(rs, func(i, j int) bool {
		if !rs[i].Time.Equal(rs[j].Time) {
			return rs[i].Time.Before(rs[j].Time)
		}
		return typeOrder(rs[i]) < typeOrder(rs[j])
	})
	l.indexPrices(rs)

	var unknown []string
	for _, r := range rs {
		if !knownTypes[r.Type] {
			unknown = append(unknown, fmt.Sprintf("%s %s %s type=%q debit=%s credit=%s", r.Label, r.Token, r.Date, r.Type, taostats.FormatNano(r.Debit), taostats.FormatNano(r.Credit)))
		}
	}

	swaps, feeOf := groupSwaps(rs)
	matchedIn := matchTransfers(rs)
	done := map[int]bool{}
	for _, j := range matchedIn {
		done[j] = true // incoming side is handled when the outgoing row is reached
	}

	for i, r := range rs {
		if done[i] || !knownTypes[r.Type] {
			continue
		}
		switch r.Type {
		case "":
			if r.HasBalance {
				l.balances[key(r.Label, r.Token)] = balance{r.Date, r.TotalBalance}
			}
			if r.HasIncome && r.DailyIncome != 0 {
				l.income(r, "emission")
			}
		case "token_swap":
			g := swaps[groupKey(r)]
			for _, j := range g.legs {
				done[j] = true
			}
			for _, j := range g.fees {
				done[j] = true
			}
			l.swap(rs, g)
		case "fee", "tip":
			if _, attached := feeOf[i]; attached {
				continue // handled with its swap (processed when the swap is reached)
			}
			l.dispose(r.Label, r.Token, amount(r), r.Date, l.fmv(r, amount(r)), r.Type, true)
		case "transfer_out", "coldkey_swap":
			if r.Debit == 0 && r.Credit > 0 {
				l.transferIn(r) // incoming coldkey_swap not matched to a tracked wallet
				continue
			}
			if j, ok := matchedIn[i]; ok {
				l.move(r.Label, rs[j].Label, r.Token, r.Token, amount(r), r.Date, "transfer from "+r.Label)
			} else {
				l.depart(r)
			}
		case "transfer_in":
			l.transferIn(r)
		case "burned_register", "subnet_registration_cost":
			qty := amount(r)
			fmv := l.fmv(r, qty)
			l.dispose(r.Label, r.Token, qty, r.Date, fmv, "burn", true)
			if l.opts.Business[r.Label] {
				l.res.Expenses = append(l.res.Expenses, Expense{r.Label, r.Token, r.Date, qty, fmv, r.Type})
			} else {
				l.gap(r, "registration_cost", fmt.Sprintf("%s %s on non-business wallet: treated as disposition at FMV $%.2f, no deduction. Ask CPA.", r.Type, taostats.FormatNano(qty), fmv), false)
			}
		case "liquidity_added":
			l.move(r.Label, r.Label, r.Token, "LP:"+r.Token, amount(r), r.Date, "liquidity_added")
			l.gap(r, "liquidity", "liquidity_added treated as non-taxable move into LP position; may be a disposition. Ask CPA.", false)
		case "liquidity_removed":
			l.removeLiquidity(r)
		case "liquidity_fees_claimed":
			l.income(r, "liquidity_fees")
		case "dust_lost":
			l.dispose(r.Label, r.Token, amount(r), r.Date, 0, "dust", true)
		}
	}
	l.finish()
	if len(unknown) > 0 {
		return l.res, &UnknownTypeError{Rows: unknown}
	}
	return l.res, nil
}

// typeOrder breaks timestamp ties: income, then incoming transfers/credits,
// then swaps, then other debits, then balance-only rows.
func typeOrder(r taostats.Row) int {
	switch {
	case r.Type == "" && r.HasIncome:
		return 0
	case r.Type == "":
		return 4
	case r.Type == "token_swap":
		return 2
	case r.Credit > 0 && r.Debit == 0:
		return 1
	default:
		return 3
	}
}

func amount(r taostats.Row) int64 {
	if r.Debit != 0 {
		return abs(r.Debit)
	}
	return abs(r.Credit)
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// ---- prices ----

func (l *ledger) indexPrices(rs []taostats.Row) {
	set := func(tok, day string, p float64) {
		if p <= 0 || math.IsNaN(p) || math.IsInf(p, 0) {
			return
		}
		m := l.prices[tok]
		if m == nil {
			m = map[string]float64{}
			l.prices[tok] = m
		}
		if _, ok := m[day]; !ok {
			m[day] = p
		}
	}
	for _, r := range rs {
		if r.HasPriceUSD {
			set(r.Token, r.Date, r.PriceUSD)
		} else if r.HasPriceTAO && r.Token != "TAO" {
			if tp, ok := l.taoPrice(r.Date); ok {
				set(r.Token, r.Date, r.PriceTAO*tp)
			}
		}
	}
}

func (l *ledger) taoPrice(day string) (float64, bool) {
	if m := l.prices["TAO"]; m != nil {
		if p, ok := m[day]; ok {
			return p, true
		}
	}
	if l.opts.TAOPrice != nil {
		return l.opts.TAOPrice(day)
	}
	return 0, false
}

// price returns USD per unit of token on day, looking back up to 7 days.
func (l *ledger) price(token, day string) (float64, bool) {
	if token == "TAO" {
		if p, ok := l.taoPrice(day); ok {
			return p, true
		}
	}
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return 0, false
	}
	for i := 0; i <= 7; i++ {
		d := t.AddDate(0, 0, -i).Format("2006-01-02")
		if p, ok := l.prices[token][d]; ok {
			return p, true
		}
		if token == "TAO" && l.opts.TAOPrice != nil {
			if p, ok := l.opts.TAOPrice(d); ok {
				return p, true
			}
		}
	}
	return 0, false
}

// fmv values qty of r.Token on r.Date, preferring the row's own price.
func (l *ledger) fmv(r taostats.Row, qty int64) float64 {
	units := float64(qty) / taostats.Nano
	if r.HasPriceUSD && r.PriceUSD > 0 {
		return units * r.PriceUSD
	}
	if r.HasPriceTAO && r.Token != "TAO" {
		if tp, ok := l.taoPrice(r.Date); ok {
			return units * r.PriceTAO * tp
		}
	}
	if p, ok := l.price(r.Token, r.Date); ok {
		return units * p
	}
	l.gap(r, "missing_price", fmt.Sprintf("no USD price for %s on %s; valued at $0", r.Token, r.Date), true)
	return 0
}

// ---- lots ----

func (l *ledger) addLot(lot Lot) {
	if lot.Qty <= 0 {
		return
	}
	l.seq++
	lot.seq = l.seq
	k := key(lot.Label, lot.Token)
	q := l.lots[k]
	p := &lot
	// FIFO by acquisition day; unknown acquisition sorts first (oldest).
	idx := sort.Search(len(q), func(i int) bool { return q[i].Acquired > lot.Acquired })
	q = append(q, nil)
	copy(q[idx+1:], q[idx:])
	q[idx] = p
	l.lots[k] = q
}

// consume removes qty FIFO. Returned pieces carry prorated basis. Shortfall
// beyond dust tolerance is returned as a zero-basis, unknown-date piece.
func (l *ledger) consume(label, token string, qty int64, day string) (pieces []Lot, short int64) {
	k := key(label, token)
	q := l.lots[k]
	rem := qty
	for len(q) > 0 && rem > 0 {
		lot := q[0]
		take := lot.Qty
		if take > rem {
			take = rem
		}
		basis := lot.BasisUSD
		if take != lot.Qty {
			basis = lot.BasisUSD * float64(take) / float64(lot.Qty)
		}
		pieces = append(pieces, Lot{Label: label, Token: token, Qty: take, BasisUSD: basis, Acquired: lot.Acquired, Source: lot.Source})
		lot.Qty -= take
		lot.BasisUSD -= basis
		rem -= take
		if lot.Qty == 0 {
			q = q[1:]
		}
	}
	l.lots[k] = q
	if rem > dustTolerance {
		pieces = append(pieces, Lot{Label: label, Token: token, Qty: rem, Acquired: "", Source: "unknown (shortfall)"})
		return pieces, rem
	}
	return pieces, 0
}

// LongTerm reports whether property acquired on acq and disposed on sold was
// held more than one year (holding period starts the day after acquisition).
func LongTerm(acq, sold string) bool {
	if acq == "" {
		return false
	}
	a, err1 := time.Parse("2006-01-02", acq)
	s, err2 := time.Parse("2006-01-02", sold)
	if err1 != nil || err2 != nil {
		return false
	}
	return s.After(a.AddDate(1, 0, 0))
}

func (l *ledger) dispose(label, token string, qty int64, day string, proceeds float64, kind string, record bool) {
	if qty <= 0 {
		return
	}
	pieces, short := l.consume(label, token, qty, day)
	if short > 0 {
		l.gapf(label, token, day, "shortfall", true, "%s of %s disposed (%s) without known lots; zero basis, short-term assumed", taostats.FormatNano(short), token, kind)
	}
	l.recordDisposal(pieces, qty, day, proceeds, kind)
}

func (l *ledger) recordDisposal(pieces []Lot, qty int64, day string, proceeds float64, kind string) {
	var total int64
	for _, p := range pieces {
		total += p.Qty
	}
	for _, p := range pieces {
		share := 0.0
		if total > 0 {
			share = float64(p.Qty) / float64(total)
		}
		l.res.Disposals = append(l.res.Disposals, Disposal{
			Label: p.Label, Token: p.Token, Qty: p.Qty, Acquired: p.Acquired, Sold: day,
			ProceedsUSD: proceeds * share, BasisUSD: p.BasisUSD, LongTerm: LongTerm(p.Acquired, day),
			Kind: kind, Business: l.opts.Business[p.Label],
		})
	}
}

// move transfers lots between (label,token) holdings keeping basis and date.
func (l *ledger) move(from, to, fromTok, toTok string, qty int64, day, src string) {
	pieces, short := l.consume(from, fromTok, qty, day)
	if short > 0 {
		l.gapf(from, fromTok, day, "shortfall", true, "moved %s %s without known lots; zero basis assigned at destination", taostats.FormatNano(short), fromTok)
	}
	for _, p := range pieces {
		p.Label, p.Token = to, toTok
		if p.Acquired == "" {
			p.Acquired = day
		}
		l.addLot(p)
	}
}

// ---- events ----

func (l *ledger) income(r taostats.Row, kind string) {
	qty := r.DailyIncome
	if kind != "emission" {
		qty = amount(r)
	}
	if qty < 0 {
		l.gap(r, "negative_income", fmt.Sprintf("negative daily income %s ignored", taostats.FormatNano(qty)), false)
		return
	}
	var usd float64
	if kind == "emission" && r.HasIncomeUSD {
		usd = r.DailyIncomeUSD
	} else {
		usd = l.fmv(r, qty)
	}
	in := Income{Label: r.Label, Token: r.Token, Date: r.Date, Qty: qty, USD: usd, Kind: kind, Business: l.opts.Business[r.Label]}
	basis := usd
	if l.opts.DeferUntilSale {
		in.Deferred = true
		basis = 0
	}
	l.res.Income = append(l.res.Income, in)
	l.addLot(Lot{Label: r.Label, Token: r.Token, Qty: qty, BasisUSD: basis, Acquired: r.Date, Source: kind})
}

func (l *ledger) transferIn(r taostats.Row) {
	qty := amount(r)
	for i := range l.opts.Overrides {
		o := &l.opts.Overrides[i]
		if o.used || o.Label != r.Label || NormToken(o.Token) != r.Token || o.Date != r.Date || (o.Qty != 0 && o.Qty != qty) {
			continue
		}
		o.used = true
		acq := o.Acquired
		if acq == "" {
			acq = r.Date
		}
		l.addLot(Lot{Label: r.Label, Token: r.Token, Qty: qty, BasisUSD: o.BasisUSD, Acquired: acq, Source: "basis override"})
		return
	}
	basis := 0.0
	if l.opts.ExternalBasis == "fmv" {
		basis = l.fmv(r, qty)
	}
	l.addLot(Lot{Label: r.Label, Token: r.Token, Qty: qty, BasisUSD: basis, Acquired: r.Date, Source: "external transfer_in (" + l.opts.ExternalBasis + " basis)"})
	l.gap(r, "unmatched_transfer_in", fmt.Sprintf("%s %s arrived from outside tracked wallets; basis set to %s ($%.2f). Use --basis-overrides if known.", taostats.FormatNano(qty), r.Token, l.opts.ExternalBasis, basis), false)
}

func (l *ledger) depart(r taostats.Row) {
	qty := amount(r)
	pieces, short := l.consume(r.Label, r.Token, qty, r.Date)
	if short > 0 {
		l.gapf(r.Label, r.Token, r.Date, "shortfall", true, "transfer_out of %s without known lots", taostats.FormatNano(short))
	}
	d := Departure{Label: r.Label, Token: r.Token, Date: r.Date, Qty: qty, Lots: pieces}
	for _, p := range pieces {
		d.BasisUSD += p.BasisUSD
	}
	l.res.Departures = append(l.res.Departures, d)
	l.gap(r, "left_tracked_wallets", fmt.Sprintf("%s %s sent outside tracked wallets (%s); not treated as a sale. If sold on an exchange, report from the 1099-DA using the exported basis.", taostats.FormatNano(qty), r.Token, r.Type), false)
}

func (l *ledger) removeLiquidity(r taostats.Row) {
	qty := amount(r)
	k := key(r.Label, "LP:"+r.Token)
	var have int64
	for _, lot := range l.lots[k] {
		have += lot.Qty
	}
	take := qty
	if take > have {
		take = have
	}
	l.move(r.Label, r.Label, "LP:"+r.Token, r.Token, take, r.Date, "liquidity_removed")
	if extra := qty - take; extra > dustTolerance {
		l.addLot(Lot{Label: r.Label, Token: r.Token, Qty: extra, Acquired: r.Date, Source: "liquidity_removed excess (zero basis)"})
		l.gap(r, "liquidity", fmt.Sprintf("liquidity_removed returned %s more %s than added; zero basis assigned. Ask CPA.", taostats.FormatNano(extra), r.Token), false)
	}
}

// ---- swaps ----

type swapGroup struct {
	legs []int
	fees []int
}

func groupKey(r taostats.Row) string {
	if r.ExtrinsicID != "" {
		return r.Label + "|x|" + r.ExtrinsicID
	}
	return fmt.Sprintf("%s|b|%d|%s", r.Label, r.Block, r.Time.Format(time.RFC3339Nano))
}

func groupSwaps(rs []taostats.Row) (map[string]*swapGroup, map[int]string) {
	g := map[string]*swapGroup{}
	for i, r := range rs {
		if r.Type == "token_swap" {
			k := groupKey(r)
			if g[k] == nil {
				g[k] = &swapGroup{}
			}
			g[k].legs = append(g[k].legs, i)
		}
	}
	feeOf := map[int]string{}
	for i, r := range rs {
		if (r.Type == "fee" || r.Type == "tip") && r.ExtrinsicID != "" {
			if s := g[groupKey(r)]; s != nil {
				s.fees = append(s.fees, i)
				feeOf[i] = groupKey(r)
			}
		}
	}
	return g, feeOf
}

func (l *ledger) swap(rs []taostats.Row, g *swapGroup) {
	// Pair debit legs with credit legs. Usually one of each.
	var debits, credits []taostats.Row
	for _, j := range g.legs {
		r := rs[j]
		if r.Debit != 0 {
			debits = append(debits, r)
		}
		if r.Credit != 0 {
			credits = append(credits, r)
		}
	}
	if len(debits) > 1 || len(credits) > 1 {
		r := rs[g.legs[0]]
		l.gap(r, "swap_shape", fmt.Sprintf("swap group has %d debit and %d credit legs; processed pairwise", len(debits), len(credits)), true)
	}
	n := len(debits)
	if len(credits) > n {
		n = len(credits)
	}
	for i := 0; i < n; i++ {
		var d, c *taostats.Row
		if i < len(debits) {
			d = &debits[i]
		}
		if i < len(credits) {
			c = &credits[i]
		}
		var fees []taostats.Row
		if i == 0 {
			for _, j := range g.fees {
				fees = append(fees, rs[j])
			}
		}
		l.swapPair(d, c, fees)
	}
}

func (l *ledger) swapPair(d, c *taostats.Row, fees []taostats.Row) {
	ref := d
	if ref == nil {
		ref = c
	}
	dTok, cTok := "", ""
	if d != nil {
		dTok = d.Token
		if c == nil {
			cTok = NormToken(d.Additional)
		}
	}
	if c != nil {
		cTok = c.Token
		if d == nil {
			dTok = NormToken(c.Additional)
		}
	}
	// Root stake/unstake (TAO <-> SN0) is not a disposition.
	if dTok != "" && dTok == cTok {
		for _, f := range fees {
			l.dispose(f.Label, f.Token, amount(f), f.Date, l.fmv(f, amount(f)), f.Type, true)
		}
		return
	}

	var feeUSD float64
	for _, f := range fees {
		v := l.fmv(f, amount(f))
		feeUSD += v
		l.dispose(f.Label, f.Token, amount(f), f.Date, v, f.Type, true)
	}

	var fmv float64
	haveFMV := false
	if c != nil {
		if v := l.fmvQuiet(*c, abs(c.Credit)); v > 0 {
			fmv, haveFMV = v, true
		}
	}
	if !haveFMV && d != nil {
		if v := l.fmvQuiet(*d, abs(d.Debit)); v > 0 {
			fmv, haveFMV = v, true
		}
	}
	if !haveFMV {
		l.gap(*ref, "missing_price", fmt.Sprintf("swap %s->%s has no USD price on either side; valued at $0", dTok, cTok), true)
	}

	switch {
	case d == nil:
		l.gap(*c, "missing_swap_leg", fmt.Sprintf("received %s %s from %s but the %s side is missing; new lot at FMV, no disposition recorded", taostats.FormatNano(c.Credit), cTok, dTok, dTok), true)
		l.addLot(Lot{Label: c.Label, Token: cTok, Qty: abs(c.Credit), BasisUSD: fmv, Acquired: c.Date, Source: "swap (debit leg missing)"})
		return
	case c == nil:
		l.gap(*d, "missing_swap_leg", fmt.Sprintf("spent %s %s for %s but the %s side is missing; disposition recorded at FMV of what was spent, no new lot", taostats.FormatNano(d.Debit), dTok, cTok, cTok), true)
		l.dispose(d.Label, dTok, abs(d.Debit), d.Date, fmv-feeUSD/2, "swap", true)
		return
	}

	if l.opts.DTaoStakeAsExchange {
		l.dispose(d.Label, dTok, abs(d.Debit), d.Date, fmv-feeUSD/2, "swap", true)
		l.addLot(Lot{Label: c.Label, Token: cTok, Qty: abs(c.Credit), BasisUSD: fmv + feeUSD/2, Acquired: c.Date, Source: "swap from " + dTok})
		return
	}
	// Non-exchange (aggressive) treatment: basis and holding period carry.
	pieces, short := l.consume(d.Label, dTok, abs(d.Debit), d.Date)
	if short > 0 {
		l.gapf(d.Label, dTok, d.Date, "shortfall", true, "swap of %s %s without known lots", taostats.FormatNano(short), dTok)
	}
	credit := abs(c.Credit)
	var given int64
	for i, p := range pieces {
		q := int64(math.Round(float64(credit) * float64(p.Qty) / float64(abs(d.Debit))))
		if i == len(pieces)-1 {
			q = credit - given
		}
		given += q
		acq := p.Acquired
		if acq == "" {
			acq = c.Date
		}
		basis := p.BasisUSD
		if i == 0 {
			basis += feeUSD / 2
		}
		l.addLot(Lot{Label: c.Label, Token: cTok, Qty: q, BasisUSD: basis, Acquired: acq, Source: "carryover from " + dTok})
	}
}

func (l *ledger) fmvQuiet(r taostats.Row, qty int64) float64 {
	units := float64(qty) / taostats.Nano
	if r.HasPriceUSD && r.PriceUSD > 0 {
		return units * r.PriceUSD
	}
	if r.HasPriceTAO && r.Token != "TAO" {
		if tp, ok := l.taoPrice(r.Date); ok {
			return units * r.PriceTAO * tp
		}
	}
	if p, ok := l.price(r.Token, r.Date); ok {
		return units * p
	}
	return 0
}

// ---- transfers ----

// matchTransfers pairs transfer_out (and outgoing coldkey_swap) rows with a
// transfer_in/coldkey_swap credit on a different tracked wallet: same
// extrinsic when both have one, else same token and amount within 10 minutes.
func matchTransfers(rs []taostats.Row) map[int]int {
	out := map[int]int{}
	usedIn := map[int]bool{}
	isOut := func(r taostats.Row) bool {
		return (r.Type == "transfer_out" || r.Type == "coldkey_swap") && r.Debit != 0
	}
	isIn := func(r taostats.Row) bool {
		return (r.Type == "transfer_in" || r.Type == "coldkey_swap") && r.Credit != 0 && r.Debit == 0
	}
	for pass := 0; pass < 2; pass++ {
		for i, o := range rs {
			if !isOut(o) {
				continue
			}
			if _, ok := out[i]; ok {
				continue
			}
			best := -1
			var bestDT time.Duration
			for j, in := range rs {
				if usedIn[j] || !isIn(in) || in.Label == o.Label || in.Token != o.Token {
					continue
				}
				if pass == 0 {
					if o.ExtrinsicID == "" || o.ExtrinsicID != in.ExtrinsicID || abs(in.Credit) != abs(o.Debit) {
						continue
					}
				} else if abs(in.Credit) != abs(o.Debit) {
					continue
				}
				dt := in.Time.Sub(o.Time)
				if dt < 0 {
					dt = -dt
				}
				if dt > 10*time.Minute {
					continue
				}
				if best < 0 || dt < bestDT {
					best, bestDT = j, dt
				}
			}
			if best >= 0 {
				out[i] = best
				usedIn[best] = true
			}
		}
	}
	return out
}

// ---- wrap-up ----

func (l *ledger) gap(r taostats.Row, kind, detail string, hard bool) {
	l.res.Gaps = append(l.res.Gaps, Gap{Label: r.Label, Token: r.Token, Date: r.Date, Kind: kind, Detail: detail, Hard: hard})
}

func (l *ledger) gapf(label, token, day, kind string, hard bool, format string, a ...any) {
	l.res.Gaps = append(l.res.Gaps, Gap{Label: label, Token: token, Date: day, Kind: kind, Detail: fmt.Sprintf(format, a...), Hard: hard})
}

func (l *ledger) finish() {
	keys := make([]string, 0, len(l.lots))
	for k := range l.lots {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	held := map[string]int64{}
	for _, k := range keys {
		for _, lot := range l.lots[k] {
			if lot.Qty > 0 {
				l.res.OpenLots = append(l.res.OpenLots, *lot)
				held[k] += lot.Qty
			}
		}
	}
	for tok, m := range l.prices {
		for d, p := range m {
			if d > l.res.LatestDay[tok] {
				l.res.LatestDay[tok], l.res.LatestPrice[tok] = d, p
			}
		}
	}
	bkeys := make([]string, 0, len(l.balances))
	for k := range l.balances {
		bkeys = append(bkeys, k)
	}
	sort.Strings(bkeys)
	for _, k := range bkeys {
		b := l.balances[k]
		parts := strings.SplitN(k, "|", 2)
		if parts[1] == "TAO" {
			continue // TAO total_balance semantics (free+staked) unverified; skip
		}
		diff := held[k] - b.qty
		if abs(diff) > taostats.Nano/100 && float64(abs(diff)) > 0.01*float64(abs(b.qty)) {
			l.gapf(parts[0], parts[1], b.day, "reconcile", false,
				"lots hold %s but Taostats balance on %s is %s (informational; missing history or balance semantics)",
				taostats.FormatNano(held[k]), b.day, taostats.FormatNano(b.qty))
		}
	}
}
