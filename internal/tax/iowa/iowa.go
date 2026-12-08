// Package iowa approximates 2026 Iowa individual income tax: a flat 3.8% on
// taxable income (SF 2442, TY2025+), using federal taxable income as the
// base, plus optional school-district and EMS surtaxes as a percent of Iowa
// tax. The 4.3% alternate tax and credits are not modeled. Confirm with IDR.
package iowa

// Rate2026 is the flat Iowa individual income tax rate.
const Rate2026 = 0.038

// Result of Compute.
type Result struct {
	Base         float64 // taxable income used (federal taxable, approx.)
	Tax          float64
	SchoolSurtax float64
	EMSSurtax    float64
	Total        float64
}

// Compute returns Iowa tax. schoolPct and emsPct are percents (e.g. 5 = 5%).
func Compute(taxable, schoolPct, emsPct float64) Result {
	if taxable < 0 {
		taxable = 0
	}
	r := Result{Base: taxable, Tax: taxable * Rate2026}
	r.SchoolSurtax = r.Tax * schoolPct / 100
	r.EMSSurtax = r.Tax * emsPct / 100
	r.Total = r.Tax + r.SchoolSurtax + r.EMSSurtax
	return r
}

// Sensitivity returns totals for school surtax 0,5,10,15,20%.
func Sensitivity(taxable, emsPct float64) map[int]float64 {
	out := map[int]float64{}
	for p := 0; p <= 20; p += 5 {
		out[p] = Compute(taxable, float64(p), emsPct).Total
	}
	return out
}
