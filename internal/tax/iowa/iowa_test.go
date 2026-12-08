package iowa

import (
	"math"
	"testing"
)

func TestCompute(t *testing.T) {
	r := Compute(100_000, 10, 0)
	if math.Abs(r.Tax-3_800) > 1e-9 || math.Abs(r.SchoolSurtax-380) > 1e-9 || math.Abs(r.Total-4_180) > 1e-9 {
		t.Fatalf("%+v", r)
	}
	if r := Compute(-5, 0, 0); r.Total != 0 {
		t.Fatalf("%+v", r)
	}
	s := Sensitivity(10_000, 0)
	if math.Abs(s[0]-380) > 1e-9 || math.Abs(s[20]-456) > 1e-9 || len(s) != 5 {
		t.Fatalf("%v", s)
	}
}
