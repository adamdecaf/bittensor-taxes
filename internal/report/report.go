// Package report renders results as text and CSV. It only ever prints wallet
// labels, never addresses.
package report

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/adamdecaf/bittensor-taxes/internal/estimate"
	"github.com/adamdecaf/bittensor-taxes/internal/ledger"
	"github.com/adamdecaf/bittensor-taxes/internal/taostats"
	"github.com/adamdecaf/bittensor-taxes/internal/tax/federal"
	"github.com/adamdecaf/bittensor-taxes/internal/tax/iowa"
)

const Disclaimer = "NOT TAX ADVICE. Simplified calculations from public data; may be wrong or incomplete. Review with a CPA before filing."

// Report gathers everything to print.
type Report struct {
	Year     int
	Status   federal.FilingStatus
	Estimate bool // no API key: ESTIMATE mode

	OtherIncomeGiven bool
	OtherIncome      float64
	W2SSWages        float64
	NIITStaking      bool
	DTaoExchange     bool
	DeferUntilSale   bool
	ExternalBasis    string
	SchoolPct        float64
	EMSPct           float64
	Business         []string
	AsOf             string

	Result  *ledger.Result
	Summary ledger.Summary
	Harvest []ledger.HarvestCandidate

	Positions []estimate.Position // estimate mode

	Federal     federal.Result // with Bittensor
	FederalBase federal.Result // without Bittensor (only when other income given)
	Iowa        iowa.Result
	IowaBase    iowa.Result
}

// BittensorOrdinary returns investment + business net income for the year.
func (r *Report) BittensorOrdinary() (inv, bizNet float64) {
	if r.Estimate {
		for _, p := range r.Positions {
			if contains(r.Business, p.Label) {
				bizNet += p.IncomeUSD
			} else {
				inv += p.IncomeUSD
			}
		}
		return inv, bizNet
	}
	return r.Summary.IncomeInvestmentUSD, r.Summary.IncomeBusinessUSD - r.Summary.ExpensesUSD
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func money(v float64) string {
	neg := v < 0
	if neg {
		v = -v
	}
	s := fmt.Sprintf("%.2f", v)
	intPart, frac := s[:len(s)-3], s[len(s)-3:]
	var b strings.Builder
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	out := "$" + b.String() + frac
	if neg {
		out = "-" + out
	}
	return out
}

// WriteText prints the human summary.
func WriteText(w io.Writer, r *Report) {
	p := func(format string, a ...any) { fmt.Fprintf(w, format+"\n", a...) }
	mode := "EXACT (Taostats tax reports)"
	if r.Estimate {
		mode = "ESTIMATE (no TAOSTATS_API_KEY; snapshot + APY back-solve)"
	}
	p("bittensor-taxes — tax year %d — %s", r.Year, mode)
	p("%s", Disclaimer)
	if r.DeferUntilSale {
		p("")
		p("*** ILLUSTRATION ONLY: --defer-until-sale models the litigating position that rewards are")
		p("*** not income until sold. This is NOT the IRS position (Rev. Rul. 2023-14). Do not file this way.")
	}
	if r.Estimate {
		p("")
		p("*** ESTIMATE: income is a lower bound and wrong if stake was added, removed or moved this year.")
		p("*** Disposals, realized gains and lot basis are UNKNOWN without a Taostats API key (not zero).")
	}
	p("")
	p("Filing status: %s   As of: %s", r.Status, r.AsOf)
	p("Options: dtao-stake-as-exchange=%v niit-staking=%v external-basis=%s business=[%s]",
		r.DTaoExchange, r.NIITStaking, r.ExternalBasis, strings.Join(r.Business, ","))
	if !r.DTaoExchange {
		p("NOTE: --dtao-stake-as-exchange=false treats TAO<->alpha swaps as non-taxable (aggressive). Disclose to CPA.")
	}

	inv, biz := r.BittensorOrdinary()
	p("")
	p("== Bittensor income %d ==", r.Year)
	if r.Estimate {
		writeEstimate(w, r)
	} else {
		s := r.Summary
		p("Ordinary income, investment wallets (Schedule 1):  %14s", money(s.IncomeInvestmentUSD))
		p("Ordinary income, business wallets (Schedule C):    %14s", money(s.IncomeBusinessUSD))
		p("Schedule C expenses (registration burns):          %14s", money(s.ExpensesUSD))
		if r.DeferUntilSale {
			p("Deferred income (illustration, not recognized):    %14s", money(s.IncomeDeferredUSD))
		}
		p("Net short-term capital gain/loss:                  %14s", money(s.ShortTermGain))
		p("Net long-term capital gain/loss:                   %14s", money(s.LongTermGain))
		p("Total proceeds / basis of disposals:               %14s / %s", money(s.ProceedsUSD), money(s.BasisUSD))
		p("")
		p("%-24s %-4s %14s %12s %14s %14s %6s", "wallet", "biz", "income", "expenses", "ST gain", "LT gain", "disp")
		labels := make([]string, 0, len(s.ByLabel))
		for l := range s.ByLabel {
			labels = append(labels, l)
		}
		sort.Strings(labels)
		for _, l := range labels {
			ls := s.ByLabel[l]
			biz := ""
			if ls.Business {
				biz = "yes"
			}
			p("%-24s %-4s %14s %12s %14s %14s %6d", l, biz, money(ls.IncomeUSD), money(ls.ExpensesUSD), money(ls.ShortTermGain), money(ls.LongTermGain), ls.Disposals)
		}
		if biz > 0 || r.Summary.IncomeBusinessUSD > 0 {
			p("")
			p("Business wallets: Taostats sums staking, owner, validating and mining income per coldkey with no")
			p("per-source split, so ALL daily income on a --business coldkey is reported on Schedule C (SE tax applies).")
		}
	}

	p("")
	p("== Federal %d (simplified: standard deduction, no credits, no QBI deduction, no AMT) ==", r.Year)
	f := r.Federal
	if r.OtherIncomeGiven {
		b := r.FederalBase
		p("%-40s %14s %14s %14s", "", "without TAO", "with TAO", "difference")
		row := func(name string, a, c float64) { p("%-40s %14s %14s %14s", name, money(a), money(c), money(c-a)) }
		row("AGI", b.AGI, f.AGI)
		row("Taxable income", b.Taxable, f.Taxable)
		row("Ordinary income tax", b.OrdinaryTax, f.OrdinaryTax)
		row("Capital gains tax (0/15/20)", b.CapGainsTax, f.CapGainsTax)
		row("Self-employment tax", b.SETax, f.SETax)
		row("Additional Medicare 0.9% (on SE)", b.AddlMedicare, f.AddlMedicare)
		row("NIIT 3.8%", b.NIIT, f.NIIT)
		row("Total federal", b.Total, f.Total)
	} else {
		p("No --other-income given.")
		p("If Bittensor is all 2026 income (standard deduction applies): AGI %s, taxable %s, federal %s.",
			money(f.AGI), money(f.Taxable), money(f.Total))
		st := r.Summary.ShortTermGain
		lt := r.Summary.LongTermGain
		ord := inv + biz
		if !r.Estimate && st > 0 {
			ord += st
		}
		p("Incremental tax if this stacks on other income already above the standard deduction:")
		p("Ordinary base (income%s): %s", map[bool]string{true: "", false: " + net ST gain"}[r.Estimate], money(ord))
		for _, rate := range federal.Rates() {
			p("  at %2.0f%% federal marginal: %14s", rate*100, money(ord*rate))
		}
		if !r.Estimate && lt > 0 {
			p("Net LT gain %s at 0%% / 15%% / 20%%: %s / %s / %s", money(lt), money(0), money(lt*.15), money(lt*.20))
		}
		if f.SETax > 0 {
			p("Self-employment tax on business net (W-2 SS wages %s): %s (+ %s Additional Medicare)", money(r.W2SSWages), money(f.SETax), money(f.AddlMedicare))
		}
		p("NIIT 3.8%% may apply if MAGI exceeds the threshold (staking included in NII: %v).", r.NIITStaking)
	}
	if f.CarryforwardST > 0 || f.CarryforwardLT > 0 {
		p("Capital loss carryforward to %d: ST %s, LT %s", r.Year+1, money(f.CarryforwardST), money(f.CarryforwardLT))
	}
	if f.QBIPossible {
		p("QBI (§199A): business income may qualify for up to 20%% deduction (not computed; taxable income %s the threshold).",
			map[bool]string{true: "is at or below", false: "is above"}[f.QBIBelowThreshold])
	}

	p("")
	p("== Iowa %d (3.8%% flat on federal taxable income, approximate; confirm with IDR) ==", r.Year)
	if r.OtherIncomeGiven {
		p("Iowa tax with TAO %s, without %s, difference %s (school surtax %.1f%%, EMS %.1f%%)",
			money(r.Iowa.Total), money(r.IowaBase.Total), money(r.Iowa.Total-r.IowaBase.Total), r.SchoolPct, r.EMSPct)
		base := r.Iowa.Base - r.IowaBase.Base
		p("School-surtax sensitivity on the Bittensor difference:")
		for pct := 0; pct <= 20; pct += 5 {
			p("  %2d%%: %s", pct, money(iowa.Compute(base, float64(pct), r.EMSPct).Total))
		}
	} else {
		p("Standalone Iowa (after federal standard deduction): %s", money(r.Iowa.Total))
		base := inv + biz - f.SEDeduction
		if !r.Estimate {
			base += f.CapitalIncluded
		}
		p("Incremental Iowa if already in a positive Iowa bracket (base %s):", money(base))
		for pct := 0; pct <= 20; pct += 5 {
			p("  school surtax %2d%%: %s", pct, money(iowa.Compute(base, float64(pct), r.EMSPct).Total))
		}
	}

	if !r.Estimate {
		writeHarvest(w, r)
		writeGaps(w, r)
	}
	p("")
	p("%s", Disclaimer)
}

func writeEstimate(w io.Writer, r *Report) {
	p := func(format string, a ...any) { fmt.Fprintf(w, format+"\n", a...) }
	p("%-24s %-6s %14s %8s %14s %14s %14s", "wallet", "token", "balance", "APY%", "YTD qty", "YTD USD", "rest-of-year")
	var tot, proj float64
	for _, ps := range r.Positions {
		p("%-24s %-6s %14.4f %8.2f %14.6f %14s %14s", ps.Label, ps.Token, ps.Balance, ps.APY, ps.IncomeQty, money(ps.IncomeUSD), money(ps.ProjectedUSD))
		for _, f := range ps.Flags {
			if !strings.HasPrefix(f, "missing TAO price") {
				p("    flag: %s", f)
			}
		}
		tot += ps.IncomeUSD
		proj += ps.ProjectedUSD
	}
	p("ESTIMATED ordinary income YTD: %s (lower bound). Projected rest of year: %s", money(tot), money(proj))
	p("Realized capital gains/losses: UNKNOWN (needs Taostats API key)")
}

func writeHarvest(w io.Writer, r *Report) {
	p := func(format string, a ...any) { fmt.Fprintf(w, format+"\n", a...) }
	p("")
	p("== Tax-loss harvest candidates (open lots below basis at latest price) ==")
	if len(r.Harvest) == 0 {
		p("none")
		return
	}
	p("%-24s %-6s %16s %12s %12s %12s %s", "wallet", "token", "qty", "basis", "value", "loss", "ST/LT qty")
	for _, h := range r.Harvest {
		p("%-24s %-6s %16s %12s %12s %12s %s/%s (price %s on %s)", h.Label, h.Token, taostats.FormatNano(h.Qty), money(h.BasisUSD), money(h.ValueUSD), money(h.LossUSD),
			taostats.FormatNano(h.ShortTermQty), taostats.FormatNano(h.LongTermQty), money(h.PriceUSD), h.PriceDay)
	}
	p("WARNING: H.R. 10357 (not enacted) would apply wash-sale rules to digital assets for dispositions")
	p("after 2026-09-14 if passed as reported. Rebuying within 30 days could be disallowed retroactively.")
	p("Capital losses offset only $3,000/yr of ordinary income ($1,500 MFS); they do not cancel staking income.")
}

func writeGaps(w io.Writer, r *Report) {
	p := func(format string, a ...any) { fmt.Fprintf(w, format+"\n", a...) }
	p("")
	p("== Data gaps and CPA flags ==")
	if len(r.Result.Gaps) == 0 {
		p("none")
		return
	}
	counts := map[string]int{}
	hard := 0
	for _, g := range r.Result.Gaps {
		counts[g.Kind]++
		if g.Hard {
			hard++
		}
	}
	kinds := make([]string, 0, len(counts))
	for k := range counts {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		p("  %-24s %d", k, counts[k])
	}
	if hard > 0 {
		p("%d HARD gap(s): results depend on missing data. See gaps.csv (--out).", hard)
	}
	shown := 0
	for _, g := range r.Result.Gaps {
		if g.Hard && shown < 10 {
			p("  ! %s %s %s: %s", g.Label, g.Token, g.Date, g.Detail)
			shown++
		}
	}
}

// WriteCSVs writes detail files into dir. In estimate mode only
// estimate-income.csv is written; Form 8949-shaped output is refused.
func WriteCSVs(dir string, r *Report) ([]string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var written []string
	write := func(name string, header []string, rows [][]string) error {
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		cw := csv.NewWriter(f)
		cw.Write(header)
		cw.WriteAll(rows)
		if err := cw.Error(); err != nil {
			f.Close()
			return err
		}
		written = append(written, path)
		return f.Close()
	}
	f2 := func(v float64) string { return fmt.Sprintf("%.2f", v) }
	if r.Estimate {
		var rows [][]string
		for _, p := range r.Positions {
			rows = append(rows, []string{"ESTIMATE", p.Label, p.Token, fmt.Sprintf("%.9f", p.Balance), fmt.Sprintf("%.4f", p.APY), fmt.Sprintf("%.9f", p.IncomeQty), f2(p.IncomeUSD), fmt.Sprintf("%.9f", p.ProjectedQty), f2(p.ProjectedUSD), strings.Join(p.Flags, "; ")})
		}
		return written, write("estimate-income.csv", []string{"mode", "wallet", "token", "balance", "apy_pct", "ytd_qty", "ytd_usd", "projected_qty", "projected_usd", "flags"}, rows)
	}

	var rows [][]string
	for _, in := range r.Result.IncomeIn(r.Year) {
		cls := "schedule1"
		if in.Business {
			cls = "scheduleC"
		}
		if in.Deferred {
			cls = "deferred-illustration"
		}
		rows = append(rows, []string{in.Date, in.Label, in.Token, taostats.FormatNano(in.Qty), f2(in.USD), in.Kind, cls})
	}
	if err := write("income-by-day.csv", []string{"date", "wallet", "token", "qty", "usd", "kind", "class"}, rows); err != nil {
		return written, err
	}

	rows = nil
	for _, d := range r.Result.DisposalsIn(r.Year) {
		acq := d.Acquired
		if acq == "" {
			acq = "VARIOUS/UNKNOWN"
		}
		term := "short"
		// On-chain activity normally has no Form 1099-DA: 2025+ Form 8949
		// digital-asset boxes I (short) / L (long). Verify with CPA.
		box := "I"
		if d.LongTerm {
			term, box = "long", "L"
		}
		desc := fmt.Sprintf("%s %s (%s)", taostats.FormatNano(d.Qty), d.Token, d.Kind)
		rows = append(rows, []string{desc, acq, d.Sold, f2(d.ProceedsUSD), f2(d.BasisUSD), "", "", f2(d.Gain()), term, box, d.Label})
	}
	if err := write("disposals-8949.csv", []string{"description", "date_acquired", "date_sold", "proceeds", "cost_basis", "adjustment_code", "adjustment_amount", "gain_or_loss", "term", "box_guess", "wallet"}, rows); err != nil {
		return written, err
	}

	rows = nil
	for _, l := range r.Result.OpenLots {
		rows = append(rows, []string{l.Label, l.Token, taostats.FormatNano(l.Qty), f2(l.BasisUSD), l.Acquired, l.Source})
	}
	if err := write("open-lots.csv", []string{"wallet", "token", "qty", "basis_usd", "acquired", "source"}, rows); err != nil {
		return written, err
	}

	rows = nil
	for _, h := range r.Harvest {
		rows = append(rows, []string{h.Label, h.Token, taostats.FormatNano(h.Qty), f2(h.BasisUSD), f2(h.ValueUSD), f2(h.LossUSD), taostats.FormatNano(h.ShortTermQty), taostats.FormatNano(h.LongTermQty), h.PriceDay, "H.R. 10357 wash-sale risk if enacted (dispositions after 2026-09-14)"})
	}
	if err := write("harvest-candidates.csv", []string{"wallet", "token", "qty", "basis_usd", "value_usd", "unrealized_usd", "st_qty", "lt_qty", "price_day", "warning"}, rows); err != nil {
		return written, err
	}

	rows = nil
	for _, d := range r.Result.Departures {
		for _, l := range d.Lots {
			rows = append(rows, []string{d.Date, d.Label, d.Token, taostats.FormatNano(l.Qty), f2(l.BasisUSD), l.Acquired})
		}
	}
	if err := write("left-tracked-wallets.csv", []string{"date_sent", "wallet", "token", "qty", "basis_usd", "acquired"}, rows); err != nil {
		return written, err
	}

	rows = nil
	for _, g := range r.Result.Gaps {
		rows = append(rows, []string{fmt.Sprint(g.Hard), g.Kind, g.Label, g.Token, g.Date, g.Detail})
	}
	return written, write("gaps.csv", []string{"hard", "kind", "wallet", "token", "date", "detail"}, rows)
}
