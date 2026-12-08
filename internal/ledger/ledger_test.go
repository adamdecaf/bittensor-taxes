package ledger

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/adamdecaf/bittensor-taxes/internal/taostats"
)

const N = taostats.Nano

// taoUSD is a synthetic flat TAO price.
func taoUSD(string) (float64, bool) { return 100, true }

func opts() Options {
	return Options{DTaoStakeAsExchange: true, ExternalBasis: "zero", TAOPrice: taoUSD, Business: map[string]bool{}}
}

func ts(day string, sec int) time.Time {
	t, _ := time.Parse("2006-01-02", day)
	return t.Add(time.Duration(sec) * time.Second)
}

func income(label, tok, day string, qty int64, usd float64) taostats.Row {
	return taostats.Row{Label: label, Token: tok, Date: day, Time: ts(day, 86000), HasIncome: true, DailyIncome: qty, DailyIncomeUSD: usd, HasIncomeUSD: true}
}

func tx(label, tok, day string, sec int, typ string, debit, credit int64, ext, add string) taostats.Row {
	return taostats.Row{Label: label, Token: tok, Date: day, Time: ts(day, sec), Type: typ, Debit: debit, Credit: credit, ExtrinsicID: ext, Additional: add}
}

func withPrice(r taostats.Row, usd float64) taostats.Row {
	r.PriceUSD, r.HasPriceUSD = usd, true
	return r
}

func near(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-6 {
		t.Errorf("%s: got %.6f want %.6f", name, got, want)
	}
}

func run(t *testing.T, o Options, rows ...taostats.Row) *Result {
	t.Helper()
	r, err := Process(rows, o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestIncomeCreatesLot(t *testing.T) {
	r := run(t, opts(), income("coldkey-a", "SN8", "2026-03-01", 2*N, 10))
	if len(r.Income) != 1 || r.Income[0].USD != 10 || r.Income[0].Business {
		t.Fatalf("%+v", r.Income)
	}
	if len(r.OpenLots) != 1 || r.OpenLots[0].Qty != 2*N || r.OpenLots[0].BasisUSD != 10 || r.OpenLots[0].Acquired != "2026-03-01" {
		t.Fatalf("%+v", r.OpenLots)
	}
	s := r.Summarize(2026)
	near(t, "inv income", s.IncomeInvestmentUSD, 10)
	if s2 := r.Summarize(2025); s2.IncomeInvestmentUSD != 0 {
		t.Fatal("year filter")
	}
}

func TestBusinessIncomeAndBurnExpense(t *testing.T) {
	o := opts()
	o.Business["miner-a"] = true
	r := run(t, o,
		income("miner-a", "TAO", "2026-01-05", 3*N, 300),
		tx("miner-a", "TAO", "2026-02-01", 10, "burned_register", 1*N, 0, "e1", ""),
	)
	s := r.Summarize(2026)
	near(t, "biz income", s.IncomeBusinessUSD, 300)
	near(t, "expense", s.ExpensesUSD, 100) // 1 TAO at $100
	if len(r.Disposals) != 1 || r.Disposals[0].Kind != "burn" {
		t.Fatalf("%+v", r.Disposals)
	}
	near(t, "burn gain", r.Disposals[0].Gain(), 0) // basis $100/TAO, FMV $100
}

func TestBurnNonBusinessFlagged(t *testing.T) {
	r := run(t, opts(),
		income("coldkey-a", "TAO", "2026-01-05", 1*N, 50),
		tx("coldkey-a", "TAO", "2026-02-01", 10, "subnet_registration_cost", 1*N, 0, "e1", ""),
	)
	if len(r.Expenses) != 0 {
		t.Fatal("no expense for investment wallet")
	}
	near(t, "gain", r.Disposals[0].Gain(), 50)
	if !hasGap(r, "registration_cost") {
		t.Fatal("expected flag")
	}
}

func TestStakeSwapIsDisposition(t *testing.T) {
	// 10 TAO bought basis $50/TAO, staked into SN8 for 400 alpha worth $1200.
	r := run(t, opts(),
		income("coldkey-a", "TAO", "2026-01-01", 10*N, 500),
		withPrice(tx("coldkey-a", "TAO", "2026-02-01", 100, "token_swap", 10*N, 0, "x1", "SN8"), 120),
		withPrice(tx("coldkey-a", "SN8", "2026-02-01", 100, "token_swap", 0, 400*N, "x1", "TAO"), 3),
	)
	if len(r.Disposals) != 1 {
		t.Fatalf("%+v", r.Disposals)
	}
	d := r.Disposals[0]
	if d.Token != "TAO" || d.Qty != 10*N || d.LongTerm {
		t.Fatalf("%+v", d)
	}
	near(t, "proceeds", d.ProceedsUSD, 1200) // FMV of alpha received
	near(t, "gain", d.Gain(), 700)
	if len(r.OpenLots) != 1 || r.OpenLots[0].Token != "SN8" || r.OpenLots[0].Qty != 400*N {
		t.Fatalf("%+v", r.OpenLots)
	}
	near(t, "alpha basis", r.OpenLots[0].BasisUSD, 1200)
}

func TestUnstakeAndFeeSplit(t *testing.T) {
	// Alpha lot basis $1200; unstake for 9 TAO at $100 = $900 with a 0.1 TAO fee ($10).
	r := run(t, opts(),
		withPrice(tx("coldkey-a", "SN8", "2026-01-01", 0, "transfer_in", 0, 400*N, "in1", ""), 3),
		income("coldkey-a", "TAO", "2026-01-01", 1*N, 100), // lot to pay the fee from
		withPrice(tx("coldkey-a", "SN8", "2026-03-01", 100, "token_swap", 400*N, 0, "x2", "TAO"), 2.25),
		tx("coldkey-a", "TAO", "2026-03-01", 100, "token_swap", 0, 9*N, "x2", "SN8"),
		tx("coldkey-a", "TAO", "2026-03-01", 100, "fee", N/10, 0, "x2", "unstake_fee"),
	)
	// Two disposals: the fee TAO and the alpha.
	var alpha, fee *Disposal
	for i := range r.Disposals {
		switch r.Disposals[i].Token {
		case "SN8":
			alpha = &r.Disposals[i]
		case "TAO":
			fee = &r.Disposals[i]
		}
	}
	if alpha == nil || fee == nil {
		t.Fatalf("%+v", r.Disposals)
	}
	near(t, "fee proceeds", fee.ProceedsUSD, 10)
	near(t, "fee basis", fee.BasisUSD, 10)
	near(t, "alpha proceeds", alpha.ProceedsUSD, 900-5) // half of fee reduces amount realized
	near(t, "alpha basis", alpha.BasisUSD, 0)           // zero external basis default
	var taoLot float64
	for _, l := range r.OpenLots {
		if l.Token == "TAO" && l.Source == "swap from SN8" {
			taoLot = l.BasisUSD
		}
	}
	near(t, "new TAO basis", taoLot, 900+5) // half of fee added to basis
	if !hasGap(r, "unmatched_transfer_in") {
		t.Fatal("expected unmatched transfer_in gap")
	}
}

func TestFIFOPartialLotsAndTerm(t *testing.T) {
	r := run(t, opts(),
		income("coldkey-a", "TAO", "2025-03-01", 1*N, 100),
		income("coldkey-a", "TAO", "2025-06-01", 1*N, 300),
		tx("coldkey-a", "TAO", "2026-03-02", 50, "dust_lost", N+N/2, 0, "", ""),
	)
	if len(r.Disposals) != 2 {
		t.Fatalf("%+v", r.Disposals)
	}
	a, b := r.Disposals[0], r.Disposals[1]
	if a.Acquired != "2025-03-01" || a.Qty != N || !a.LongTerm {
		t.Fatalf("first %+v", a)
	}
	if b.Acquired != "2025-06-01" || b.Qty != N/2 || b.LongTerm {
		t.Fatalf("second %+v", b)
	}
	near(t, "partial basis", b.BasisUSD, 150)
	near(t, "dust proceeds", a.ProceedsUSD+b.ProceedsUSD, 0)
	if len(r.OpenLots) != 1 || r.OpenLots[0].Qty != N/2 {
		t.Fatalf("%+v", r.OpenLots)
	}
	near(t, "remaining basis", r.OpenLots[0].BasisUSD, 150)
	s := r.Summarize(2026)
	near(t, "LT", s.LongTermGain, -100)
	near(t, "ST", s.ShortTermGain, -150)
}

func TestLongTermBoundary(t *testing.T) {
	if LongTerm("2025-03-01", "2026-03-01") {
		t.Error("exactly one year is short-term")
	}
	if !LongTerm("2025-03-01", "2026-03-02") {
		t.Error("one year and a day is long-term")
	}
	if LongTerm("", "2030-01-01") {
		t.Error("unknown acquisition is short-term")
	}
	// Leap day: anniversary is treated as Mar 1 (conservative), so Mar 1 is
	// still short-term and Mar 2 is long-term.
	if LongTerm("2024-02-29", "2025-03-01") || !LongTerm("2024-02-29", "2025-03-02") {
		t.Error("leap day")
	}
}

func TestOwnWalletTransferKeepsBasisAndDate(t *testing.T) {
	r := run(t, opts(),
		income("coldkey-a", "TAO", "2025-01-10", 2*N, 600),
		tx("coldkey-a", "TAO", "2026-01-01", 100, "transfer_out", 2*N, 0, "t1", ""),
		tx("coldkey-b", "TAO", "2026-01-01", 100, "transfer_in", 0, 2*N, "t1", ""),
		tx("coldkey-b", "TAO", "2026-02-01", 100, "dust_lost", 1*N, 0, "", ""),
	)
	if len(r.Gaps) != 0 {
		t.Fatalf("gaps %+v", r.Gaps)
	}
	d := r.Disposals[0]
	if d.Label != "coldkey-b" || d.Acquired != "2025-01-10" || !d.LongTerm {
		t.Fatalf("%+v", d)
	}
	near(t, "carried basis", d.BasisUSD, 300)
}

func TestTransferMatchWithoutExtrinsic(t *testing.T) {
	r := run(t, opts(),
		income("coldkey-a", "TAO", "2026-01-01", 1*N, 100),
		tx("coldkey-b", "TAO", "2026-01-02", 30, "transfer_in", 0, N, "", ""), // credit seen 18s earlier
		tx("coldkey-a", "TAO", "2026-01-02", 48, "transfer_out", N, 0, "", ""),
	)
	if len(r.Gaps) != 0 || len(r.OpenLots) != 1 || r.OpenLots[0].Label != "coldkey-b" || r.OpenLots[0].BasisUSD != 100 {
		t.Fatalf("%+v %+v", r.Gaps, r.OpenLots)
	}
}

func TestUnmatchedTransferOutIsDeparture(t *testing.T) {
	r := run(t, opts(),
		income("coldkey-a", "TAO", "2026-01-01", 1*N, 100),
		tx("coldkey-a", "TAO", "2026-01-05", 10, "transfer_out", N, 0, "t9", ""),
	)
	if len(r.Disposals) != 0 || len(r.Departures) != 1 || r.Departures[0].BasisUSD != 100 {
		t.Fatalf("%+v %+v", r.Disposals, r.Departures)
	}
}

func TestExternalBasisFMVAndOverride(t *testing.T) {
	o := opts()
	o.ExternalBasis = "fmv"
	r := run(t, o, tx("coldkey-a", "TAO", "2026-01-05", 10, "transfer_in", 0, 2*N, "", ""))
	near(t, "fmv basis", r.OpenLots[0].BasisUSD, 200)

	o = opts()
	o.Overrides = []BasisOverride{{Label: "coldkey-a", Token: "TAO", Date: "2026-01-05", BasisUSD: 42, Acquired: "2024-01-01"}}
	r = run(t, o, tx("coldkey-a", "TAO", "2026-01-05", 10, "transfer_in", 0, 2*N, "", ""))
	if r.OpenLots[0].BasisUSD != 42 || r.OpenLots[0].Acquired != "2024-01-01" || hasGap(r, "unmatched_transfer_in") {
		t.Fatalf("%+v %+v", r.OpenLots, r.Gaps)
	}
}

func TestRootStakeNotDisposition(t *testing.T) {
	r := run(t, opts(),
		income("coldkey-a", "TAO", "2026-01-01", 5*N, 500),
		tx("coldkey-a", "TAO", "2026-01-02", 10, "token_swap", 5*N, 0, "r1", "SN0"),
		tx("coldkey-a", "SN0", "2026-01-02", 10, "token_swap", 0, 5*N, "r1", "TAO"),
	)
	if len(r.Disposals) != 0 || len(r.OpenLots) != 1 || r.OpenLots[0].Qty != 5*N {
		t.Fatalf("%+v %+v", r.Disposals, r.OpenLots)
	}
}

func TestCarryoverWhenNotExchange(t *testing.T) {
	o := opts()
	o.DTaoStakeAsExchange = false
	r := run(t, o,
		income("coldkey-a", "TAO", "2025-01-01", 10*N, 500),
		withPrice(tx("coldkey-a", "TAO", "2026-02-01", 100, "token_swap", 10*N, 0, "x1", "SN8"), 120),
		withPrice(tx("coldkey-a", "SN8", "2026-02-01", 100, "token_swap", 0, 400*N, "x1", "TAO"), 3),
	)
	if len(r.Disposals) != 0 || r.OpenLots[0].BasisUSD != 500 || r.OpenLots[0].Acquired != "2025-01-01" || r.OpenLots[0].Qty != 400*N {
		t.Fatalf("%+v %+v", r.Disposals, r.OpenLots)
	}
}

func TestDeferUntilSale(t *testing.T) {
	o := opts()
	o.DeferUntilSale = true
	r := run(t, o, income("coldkey-a", "TAO", "2026-01-01", 1*N, 100), tx("coldkey-a", "TAO", "2026-02-01", 10, "dust_lost", N, 0, "", ""))
	s := r.Summarize(2026)
	if s.IncomeInvestmentUSD != 0 || s.IncomeDeferredUSD != 100 || r.Disposals[0].BasisUSD != 0 {
		t.Fatalf("%+v %+v", s, r.Disposals)
	}
}

func TestLiquidity(t *testing.T) {
	r := run(t, opts(),
		income("coldkey-a", "TAO", "2026-01-01", 2*N, 200),
		tx("coldkey-a", "TAO", "2026-01-02", 10, "liquidity_added", 2*N, 0, "", ""),
		tx("coldkey-a", "TAO", "2026-01-03", 10, "liquidity_fees_claimed", 0, N/10, "", ""),
		tx("coldkey-a", "TAO", "2026-01-04", 10, "liquidity_removed", 0, 2*N, "", ""),
	)
	s := r.Summarize(2026)
	near(t, "fees income", s.IncomeInvestmentUSD, 210)
	var tao int64
	for _, l := range r.OpenLots {
		if l.Token == "TAO" {
			tao += l.Qty
		}
	}
	if tao != 2*N+N/10 || len(r.Disposals) != 0 || !hasGap(r, "liquidity") {
		t.Fatalf("%+v %+v", r.OpenLots, r.Gaps)
	}
}

func TestShortfallIsHardGap(t *testing.T) {
	r := run(t, opts(), tx("coldkey-a", "TAO", "2026-01-04", 10, "dust_lost", N, 0, "", ""))
	if len(r.Disposals) != 1 || r.Disposals[0].Acquired != "" || r.Disposals[0].LongTerm {
		t.Fatalf("%+v", r.Disposals)
	}
	found := false
	for _, g := range r.Gaps {
		found = found || (g.Kind == "shortfall" && g.Hard)
	}
	if !found {
		t.Fatal("expected hard shortfall gap")
	}
}

func TestUnknownTypeIsError(t *testing.T) {
	_, err := Process([]taostats.Row{tx("coldkey-a", "TAO", "2026-01-04", 10, "teleport", N, 0, "", "")}, opts())
	var ute *UnknownTypeError
	if !errors.As(err, &ute) || len(ute.Rows) != 1 {
		t.Fatalf("err=%v", err)
	}
}

func TestHarvest(t *testing.T) {
	r := run(t, opts(),
		withPrice(income("coldkey-a", "SN8", "2026-01-01", 10*N, 50), 5),
		withPrice(taostats.Row{Label: "coldkey-a", Token: "SN8", Date: "2026-12-01", Time: ts("2026-12-01", 0), HasBalance: true, TotalBalance: 10 * N}, 2),
	)
	h := r.Harvest("2026-12-08", nil)
	if len(h) != 1 || h[0].Token != "SN8" {
		t.Fatalf("%+v", h)
	}
	near(t, "loss", h[0].LossUSD, -30)
}

func hasGap(r *Result, kind string) bool {
	for _, g := range r.Gaps {
		if g.Kind == kind {
			return true
		}
	}
	return false
}
