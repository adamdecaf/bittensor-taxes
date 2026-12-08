package federal

import (
	"math"
	"testing"
)

func near(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.005 {
		t.Errorf("%s: got %.4f want %.4f", name, got, want)
	}
}

func TestOrdinaryTaxSingleAllBrackets(t *testing.T) {
	// 1,240 + 4,560 + 12,166 + 23,058 + 17,424 + 134,531.25 + 21,978
	near(t, "700k", OrdinaryTax(Single, 700_000), 214_957.25)
	near(t, "0", OrdinaryTax(Single, 0), 0)
	near(t, "12,400", OrdinaryTax(Single, 12_400), 1_240)
	near(t, "mfj 24,800", OrdinaryTax(MFJ, 24_800), 2_480)
	// Rev. Proc. 2025-32: $17,966 + 24% of excess over $105,700.
	near(t, "single 105,700", OrdinaryTax(Single, 105_700), 17_966)
	near(t, "single 201,775", OrdinaryTax(Single, 201_775), 41_024)
	// HOH: $1,770 + 12% of $49,750 + 22% of $38,250 = $16,155 at $105,700;
	// plus 24% of $96,050 = $39,207 at the top of 24%.
	near(t, "hoh 17,700", OrdinaryTax(HOH, 17_700), 1_770)
	near(t, "hoh 105,700", OrdinaryTax(HOH, 105_700), 16_155)
	near(t, "hoh 201,750", OrdinaryTax(HOH, 201_750), 39_207)
}

func TestSimpleStakingIncome(t *testing.T) {
	r, err := Compute(Input{Status: Single, InvestmentIncome: 50_000, NIITIncludesStaking: true})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "taxable", r.Taxable, 33_900)
	near(t, "tax", r.OrdinaryTax, 3_820) // 1,240 + 12% x 21,500
	near(t, "niit", r.NIIT, 0)
	near(t, "total", r.Total, 3_820)
}

func TestLTCGStacking(t *testing.T) {
	r, _ := Compute(Input{Status: Single, OtherOrdinary: 40_000, LongTerm: 30_000})
	near(t, "taxable", r.Taxable, 53_900)
	near(t, "ord taxable", r.OrdinaryTaxable, 23_900)
	near(t, "ord tax", r.OrdinaryTax, 2_620)
	// 25,550 at 0% (up to 49,450), 4,450 at 15%
	near(t, "cg tax", r.CapGainsTax, 667.50)

	// ST loss nets against LT before preferential rates.
	r, _ = Compute(Input{Status: Single, OtherOrdinary: 100_000, ShortTerm: -10_000, LongTerm: 30_000})
	near(t, "pref", r.PreferentialInc, 20_000)
	near(t, "cg tax", r.CapGainsTax, 3_000)
}

func TestLTCG20Band(t *testing.T) {
	r, _ := Compute(Input{Status: Single, OtherOrdinary: 516_100, LongTerm: 100_000})
	// ordinary taxable 500,000; 45,500 at 15% then 54,500 at 20%
	near(t, "cg tax", r.CapGainsTax, 0.15*45_500+0.20*54_500)
}

func TestNIIT(t *testing.T) {
	r, _ := Compute(Input{Status: Single, OtherOrdinary: 250_000, InvestmentIncome: 20_000, LongTerm: 10_000, NIITIncludesStaking: true})
	near(t, "niit", r.NIIT, 0.038*30_000)
	r, _ = Compute(Input{Status: Single, OtherOrdinary: 250_000, InvestmentIncome: 20_000, LongTerm: 10_000})
	near(t, "niit no staking", r.NIIT, 0.038*10_000)
	// MAGI just over the threshold limits NIIT to the excess.
	r, _ = Compute(Input{Status: Single, OtherOrdinary: 195_000, InvestmentIncome: 10_000, NIITIncludesStaking: true})
	near(t, "niit edge", r.NIIT, 0.038*5_000)
	r, _ = Compute(Input{Status: MFJ, OtherOrdinary: 240_000, InvestmentIncome: 10_000, NIITIncludesStaking: true})
	near(t, "mfj at threshold", r.NIIT, 0)
}

func TestSEWageBaseCap(t *testing.T) {
	r, _ := Compute(Input{Status: Single, OtherOrdinary: 180_000, W2SSWages: 180_000, BusinessNet: 100_000})
	near(t, "ne", r.SEEarnings, 92_350)
	near(t, "se", r.SETax, 0.124*4_500+0.029*92_350) // only 4,500 of SS base left
	near(t, "addl", r.AddlMedicare, 0.009*(92_350-20_000))
	near(t, "deduction", r.SEDeduction, (0.124*4_500+0.029*92_350)/2)
	if !r.QBIPossible {
		t.Error("QBI flag")
	}

	r, _ = Compute(Input{Status: Single, BusinessNet: 10_000})
	near(t, "se small", r.SETax, 0.153*9_235)
	near(t, "addl small", r.AddlMedicare, 0)

	r, _ = Compute(Input{Status: Single, BusinessNet: 400})
	near(t, "under 400", r.SETax, 0)
}

func TestCapitalLossLimit(t *testing.T) {
	r, _ := Compute(Input{Status: Single, OtherOrdinary: 50_000, ShortTerm: -5_000, LongTerm: -1_000})
	near(t, "included", r.CapitalIncluded, -3_000)
	near(t, "carry st", r.CarryforwardST, 2_000)
	near(t, "carry lt", r.CarryforwardLT, 1_000)

	r, _ = Compute(Input{Status: MFS, OtherOrdinary: 50_000, LongTerm: -4_000})
	near(t, "mfs included", r.CapitalIncluded, -1_500)
	near(t, "mfs carry lt", r.CarryforwardLT, 2_500)

	r, _ = Compute(Input{Status: Single, ShortTerm: 2_000, LongTerm: -7_000})
	near(t, "mixed", r.CapitalIncluded, -3_000)
	near(t, "mixed carry", r.CarryforwardLT, 2_000)
}

func TestTablesAndQBI(t *testing.T) {
	if Tables2026[Single].QBIThreshold != 201_750 || Tables2026[MFJ].QBIThreshold != 403_500 || Tables2026[MFS].QBIThreshold != 201_775 || Tables2026[HOH].QBIThreshold != 201_750 {
		t.Error("QBI thresholds")
	}
	if Tables2026[Single].StdDeduction != 16_100 || Tables2026[MFJ].StdDeduction != 32_200 || Tables2026[HOH].StdDeduction != 24_150 {
		t.Error("std deduction")
	}
	if _, err := ParseStatus("bogus"); err == nil {
		t.Error("status")
	}
}
