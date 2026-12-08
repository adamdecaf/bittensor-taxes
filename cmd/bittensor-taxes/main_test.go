package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Synthetic keys built at runtime; source never holds an address literal.
var (
	fakeA = "5" + strings.Repeat("D", 47)
	fakeB = "5" + strings.Repeat("E", 47)
)

func fixedNow() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) }

func noenv(string) string { return "" }

func writeWallets(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "wallets.json")
	body := `{"wallets":[{"label":"coldkey-a","coldkey":"` + fakeA + `"},{"label":"miner-b","coldkey":"` + fakeB + `"}]}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func assertNoKeys(t *testing.T, outs ...string) {
	t.Helper()
	for _, o := range outs {
		if strings.Contains(o, fakeA) || strings.Contains(o, fakeB) {
			t.Fatalf("coldkey leaked in output:\n%s", o)
		}
	}
}

func TestExamplesCSV(t *testing.T) {
	var out, errb bytes.Buffer
	outDir := t.TempDir()
	code := run([]string{"--csv-dir", "../../examples", "--year", "2025", "--wallets", filepath.Join(t.TempDir(), "none.json"), "--out", outDir}, &out, &errb, noenv, fixedNow)
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, errb.String())
	}
	s := out.String()
	for _, want := range []string{"NOT TAX ADVICE", "coldkey-a", "Net short-term capital gain/loss", "unmatched_transfer_in", "Tax-loss harvest"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	for _, f := range []string{"income-by-day.csv", "disposals-8949.csv", "open-lots.csv", "harvest-candidates.csv", "gaps.csv", "left-tracked-wallets.csv"} {
		if _, err := os.Stat(filepath.Join(outDir, f)); err != nil {
			t.Error(err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(outDir, "disposals-8949.csv"))
	if !strings.Contains(string(b), "TAO (swap)") {
		t.Errorf("disposals:\n%s", b)
	}
}

func TestAPIEndToEnd(t *testing.T) {
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "secret-test-key" {
			w.WriteHeader(401)
			return
		}
		q := r.URL.Query()
		calls[r.URL.Path+" "+q.Get("token")]++
		if r.URL.Path == "/v1/tax/active-tokens" {
			w.WriteHeader(404)
			return
		}
		ck, tok := q.Get("coldkey"), q.Get("token")
		if q.Get("date_start") != "2026-01-01" {
			w.WriteHeader(404) // nothing in 2025
			return
		}
		switch {
		case ck == fakeA && tok == "TAO":
			w.Write([]byte(`{"data":[
{"timestamp":"2026-01-10T23:59:00Z","token":"TAO","transaction_type":null,"daily_income":"1.5","daily_income_usd":"450","date":"2026-01-10"},
{"timestamp":"2026-02-01T10:00:00Z","token":"TAO","transaction_type":"token_swap","debit_amount":"1.0","extrinsic_id":"100-1","additional_data":"SN8"},
{"timestamp":"2026-03-01T10:00:00Z","token":"TAO","transaction_type":"transfer_out","debit_amount":"0.5","extrinsic_id":"200-1"}
]}`))
		case ck == fakeA && tok == "SN8":
			w.Write([]byte(`{"data":[
{"timestamp":"2026-02-01T10:00:00Z","token":"SN8","transaction_type":"token_swap","credit_amount":"50","extrinsic_id":"100-1","additional_data":"TAO","token_price_in_usd":"4"},
{"timestamp":"2026-12-07T23:59:00Z","token":"SN8","transaction_type":null,"total_balance":"50","token_price_in_usd":"2","date":"2026-12-07"}
]}`))
		case ck == fakeB && tok == "TAO":
			w.Write([]byte(`{"data":[
{"timestamp":"2026-01-05T23:59:00Z","token":"TAO","transaction_type":null,"daily_income":"2","daily_income_usd":"500","date":"2026-01-05"},
{"timestamp":"2026-02-01T23:59:00Z","token":"TAO","transaction_type":"burned_register","debit_amount":"1","token_price_in_usd":"200"},
{"timestamp":"2026-03-01T10:00:20Z","token":"TAO","transaction_type":"transfer_in","credit_amount":"0.5","extrinsic_id":"200-1"}
]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	wp := writeWallets(t, dir)
	env := func(k string) string {
		if k == "TAOSTATS_API_KEY" {
			return "secret-test-key"
		}
		return ""
	}
	var out, errb bytes.Buffer
	code := run([]string{"--wallets", wp, "--api-base", srv.URL, "--cache-dir", filepath.Join(dir, "cache"), "--snapshots", filepath.Join(dir, "none"),
		"--business", "miner-b", "--other-income", "100000", "--out", filepath.Join(dir, "out")}, &out, &errb, env, fixedNow)
	if code != 0 {
		t.Fatalf("code=%d\nstderr=%s\nstdout=%s", code, errb.String(), out.String())
	}
	s := out.String()
	assertNoKeys(t, s, errb.String())
	if strings.Contains(s+errb.String(), "secret-test-key") {
		t.Fatal("api key echoed")
	}
	if calls["/v1/tax/report SN8"] == 0 {
		t.Fatalf("SN8 not discovered from swap rows: %v", calls)
	}
	for _, want := range []string{
		"Ordinary income, investment wallets (Schedule 1):          $450.00",
		"Ordinary income, business wallets (Schedule C):            $500.00",
		"Schedule C expenses (registration burns):                  $200.00",
		// stake: 1 TAO basis $300 -> 50 alpha FMV $200 = -100; burn: 1 TAO basis $250 at FMV $200 = -50
		"Net short-term capital gain/loss:                         -$150.00",
		"Data gaps and CPA flags == none",
		"without TAO", "QBI", "Iowa",
	} {
		if !strings.Contains(squash(s), squash(want)) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
}

func TestEstimateModeRefuses8949(t *testing.T) {
	dir := t.TempDir()
	wp := writeWallets(t, dir)
	snaps := filepath.Join(dir, "snaps")
	os.MkdirAll(snaps, 0o700)
	snap := `{"timestamp":"2026-12-08T15:00:00Z","created_on_date":"2026-06-01","balance_staked_root":"10000000000","balance_staked_root_24hr_ago":"9999000000",
"alpha_balances":[{"coldkey":"` + fakeA + `","netuid":8,"balance":"100000000000","balance_as_tao":"5000000000"}],
"alpha_balances_24hr_ago":[{"coldkey":"` + fakeA + `","netuid":8,"balance":"99950000000","balance_as_tao":"5000000000"}]}`
	os.WriteFile(filepath.Join(snaps, "coldkey-a.json"), []byte(snap), 0o600)
	outDir := filepath.Join(dir, "out")
	var out, errb bytes.Buffer
	code := run([]string{"--wallets", wp, "--snapshots", snaps, "--out", outDir}, &out, &errb, noenv, fixedNow)
	if code != 0 {
		t.Fatalf("code=%d %s", code, errb.String())
	}
	s := out.String()
	assertNoKeys(t, s, errb.String())
	if !strings.Contains(s, "ESTIMATE") || !strings.Contains(s, "UNKNOWN") {
		t.Fatalf("%s", s)
	}
	if _, err := os.Stat(filepath.Join(outDir, "disposals-8949.csv")); err == nil {
		t.Fatal("8949 CSV written in estimate mode")
	}
	if _, err := os.Stat(filepath.Join(outDir, "estimate-income.csv")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errb.String(), "refusing") {
		t.Fatal(errb.String())
	}
}

func TestBadFlags(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"--filing-status", "nope"}, &out, &errb, noenv, fixedNow); code != 2 {
		t.Fatal(code)
	}
	if code := run([]string{"--external-basis", "magic"}, &out, &errb, noenv, fixedNow); code != 2 {
		t.Fatal(code)
	}
}

// squash collapses whitespace so assertions ignore column widths.
func squash(s string) string { return strings.Join(strings.Fields(s), " ") }
