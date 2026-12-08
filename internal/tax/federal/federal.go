// Package federal computes simplified 2026 US federal income tax pieces that
// matter for Bittensor income: ordinary brackets, LTCG stacking, NIIT, SE tax
// (with Additional Medicare) and the capital-loss limit.
//
// Simplifications: standard deduction only, no credits, no QBI deduction
// (flagged only), no AMT, no 25%/28% gain classes. Not tax advice.
package federal

import (
	"fmt"
	"math"
	"strings"
)

type FilingStatus string

const (
	Single FilingStatus = "single"
	MFJ    FilingStatus = "mfj"
	MFS    FilingStatus = "mfs"
	HOH    FilingStatus = "hoh"
)

// ParseStatus accepts single|mfj|mfs|hoh.
func ParseStatus(s string) (FilingStatus, error) {
	switch fs := FilingStatus(strings.ToLower(strings.TrimSpace(s))); fs {
	case Single, MFJ, MFS, HOH:
		return fs, nil
	}
	return "", fmt.Errorf("unknown filing status %q (single|mfj|mfs|hoh)", s)
}

// Bracket: income up to Upper is taxed at Rate.
type Bracket struct {
	Upper float64
	Rate  float64
}

// Table holds one filing status's 2026 parameters.
type Table struct {
	Brackets              []Bracket
	StdDeduction          float64
	LTCG0Max              float64 // top of 0% LTCG band (taxable income)
	LTCG15Max             float64 // top of 15% LTCG band
	NIITThreshold         float64 // §1411, not indexed
	AddlMedicareThreshold float64 // §3101(b)(2), not indexed
	CapitalLossLimit      float64
	QBIThreshold          float64 // §199A threshold (phase-in start)
}

// SSWageBase2026 is the 2026 Social Security wage base (SSA).
const SSWageBase2026 = 184_500

var inf = math.Inf(1)

// Tables2026 from Rev. Proc. 2025-32 (brackets, standard deduction, LTCG
// breakpoints, §199A thresholds). HOH and MFS LTCG breakpoints were checked
// against quoted Rev. Proc. 2025-32 tables.
var Tables2026 = map[FilingStatus]Table{
	Single: {
		Brackets:     []Bracket{{12_400, .10}, {50_400, .12}, {105_700, .22}, {201_775, .24}, {256_225, .32}, {640_600, .35}, {inf, .37}},
		StdDeduction: 16_100, LTCG0Max: 49_450, LTCG15Max: 545_500,
		NIITThreshold: 200_000, AddlMedicareThreshold: 200_000, CapitalLossLimit: 3_000, QBIThreshold: 201_750,
	},
	MFJ: {
		Brackets:     []Bracket{{24_800, .10}, {100_800, .12}, {211_400, .22}, {403_550, .24}, {512_450, .32}, {768_700, .35}, {inf, .37}},
		StdDeduction: 32_200, LTCG0Max: 98_900, LTCG15Max: 613_700,
		NIITThreshold: 250_000, AddlMedicareThreshold: 250_000, CapitalLossLimit: 3_000, QBIThreshold: 403_500,
	},
	MFS: {
		Brackets:     []Bracket{{12_400, .10}, {50_400, .12}, {105_700, .22}, {201_775, .24}, {256_225, .32}, {384_350, .35}, {inf, .37}},
		StdDeduction: 16_100, LTCG0Max: 49_450, LTCG15Max: 306_850,
		NIITThreshold: 125_000, AddlMedicareThreshold: 125_000, CapitalLossLimit: 1_500, QBIThreshold: 201_775,
	},
	HOH: {
		Brackets:     []Bracket{{17_700, .10}, {67_450, .12}, {105_700, .22}, {201_750, .24}, {256_200, .32}, {640_600, .35}, {inf, .37}},
		StdDeduction: 24_150, LTCG0Max: 66_200, LTCG15Max: 579_600,
		NIITThreshold: 200_000, AddlMedicareThreshold: 200_000, CapitalLossLimit: 3_000, QBIThreshold: 201_750,
	},
}

// Rates returns the ordinary bracket rates (10%..37%).
func Rates() []float64 { return []float64{.10, .12, .22, .24, .32, .35, .37} }

// OrdinaryTax applies the bracket table to taxable ordinary income.
func OrdinaryTax(fs FilingStatus, taxable float64) float64 {
	t := Tables2026[fs]
	tax, lower := 0.0, 0.0
	for _, b := range t.Brackets {
		if taxable <= lower {
			break
		}
		tax += (math.Min(taxable, b.Upper) - lower) * b.Rate
		lower = b.Upper
	}
	return tax
}

// Input to Compute. All USD.
type Input struct {
	Status        FilingStatus
	OtherOrdinary float64 // wages, interest etc. already in AGI (not from Bittensor)
	W2SSWages     float64 // Social Security wages (for SE wage-base cap and 0.9% threshold)

	InvestmentIncome float64 // staking/emission income from investment wallets (Schedule 1)
	BusinessNet      float64 // Schedule C net profit (gross - expenses)
	ShortTerm        float64 // net short-term capital gain/loss
	LongTerm         float64 // net long-term capital gain/loss

	NIITIncludesStaking bool // count InvestmentIncome as NII (conservative default)
}

// Result of Compute.
type Result struct {
	CapitalIncluded float64 // amount of net capital gain/loss in AGI
	CarryforwardST  float64
	CarryforwardLT  float64
	PreferentialInc float64 // net capital gain taxed at 0/15/20

	SEEarnings   float64
	SETax        float64 // 12.4% SS (capped) + 2.9% Medicare
	SEDeduction  float64
	AddlMedicare float64 // 0.9% on SE earnings over threshold (after wages)

	AGI             float64
	Taxable         float64
	OrdinaryTaxable float64
	OrdinaryTax     float64
	CapGainsTax     float64
	NII             float64
	NIIT            float64

	Total float64 // income tax + SE + Additional Medicare + NIIT

	QBIPossible       bool
	QBIBelowThreshold bool
}

// Compute runs the simplified 2026 federal calculation.
func Compute(in Input) (Result, error) {
	t, ok := Tables2026[in.Status]
	if !ok {
		return Result{}, fmt.Errorf("unknown filing status %q", in.Status)
	}
	var r Result

	// Schedule D netting and loss limit.
	net := in.ShortTerm + in.LongTerm
	if net >= 0 {
		r.CapitalIncluded = net
		r.PreferentialInc = math.Max(0, in.LongTerm+math.Min(0, in.ShortTerm))
	} else {
		allowed := math.Min(-net, t.CapitalLossLimit)
		r.CapitalIncluded = -allowed
		switch {
		case in.ShortTerm < 0 && in.LongTerm < 0:
			usedST := math.Min(-in.ShortTerm, allowed)
			r.CarryforwardST = -in.ShortTerm - usedST
			r.CarryforwardLT = -in.LongTerm - (allowed - usedST)
		case in.ShortTerm < 0:
			r.CarryforwardST = -net - allowed
		default:
			r.CarryforwardLT = -net - allowed
		}
	}

	// Self-employment tax (Schedule SE) and Additional Medicare (Form 8959).
	if in.BusinessNet > 0 {
		ne := in.BusinessNet * 0.9235
		if ne >= 400 {
			r.SEEarnings = ne
			ss := 0.124 * math.Min(ne, math.Max(0, SSWageBase2026-in.W2SSWages))
			med := 0.029 * ne
			r.SETax = ss + med
			r.SEDeduction = r.SETax / 2
			r.AddlMedicare = 0.009 * math.Max(0, ne-math.Max(0, t.AddlMedicareThreshold-in.W2SSWages))
		}
	}

	r.AGI = in.OtherOrdinary + in.InvestmentIncome + in.BusinessNet + r.CapitalIncluded - r.SEDeduction
	r.Taxable = math.Max(0, r.AGI-t.StdDeduction)
	r.PreferentialInc = math.Min(r.PreferentialInc, r.Taxable)
	r.OrdinaryTaxable = r.Taxable - r.PreferentialInc
	r.OrdinaryTax = OrdinaryTax(in.Status, r.OrdinaryTaxable)

	// LTCG stacked on top of ordinary taxable income.
	at0 := math.Min(r.PreferentialInc, math.Max(0, t.LTCG0Max-r.OrdinaryTaxable))
	rem := r.PreferentialInc - at0
	at15 := math.Min(rem, math.Max(0, t.LTCG15Max-(r.OrdinaryTaxable+at0)))
	at20 := rem - at15
	r.CapGainsTax = 0.15*at15 + 0.20*at20

	// NIIT (§1411). Staking income inclusion is unsettled; default include.
	nii := r.CapitalIncluded
	if in.NIITIncludesStaking {
		nii += in.InvestmentIncome
	}
	r.NII = math.Max(0, nii)
	r.NIIT = 0.038 * math.Min(r.NII, math.Max(0, r.AGI-t.NIITThreshold))

	r.QBIPossible = in.BusinessNet > 0
	r.QBIBelowThreshold = r.Taxable <= t.QBIThreshold

	r.Total = r.OrdinaryTax + r.CapGainsTax + r.SETax + r.AddlMedicare + r.NIIT
	return r, nil
}
