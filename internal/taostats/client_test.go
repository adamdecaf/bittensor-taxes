package taostats

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

var fakeKey = "5" + strings.Repeat("C", 47) // synthetic, built at runtime

func d(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestChunks(t *testing.T) {
	got := Chunks(d("2025-03-15"), d("2026-12-31"))
	if len(got) != 2 {
		t.Fatalf("%v", got)
	}
	if got[0].Start != d("2025-03-15") || got[0].End != d("2025-12-31") || got[1].Start != d("2026-01-01") || got[1].End != d("2026-12-31") {
		t.Fatalf("%v", got)
	}
	for _, c := range got {
		if c.End.After(c.Start.AddDate(1, 0, -1)) {
			t.Fatalf("chunk over 12 months: %v", c)
		}
	}
	if n := len(Chunks(d("2026-02-01"), d("2026-02-01"))); n != 1 {
		t.Fatal(n)
	}
}

func TestReportRequestAndAuth(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/tax/report" {
			t.Errorf("path %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "test-key" {
			t.Errorf("auth header %q (no Bearer expected)", got)
		}
		q := r.URL.Query()
		if q.Get("coldkey") != fakeKey || q.Get("token") != "SN8" || q.Get("format") != "json" {
			t.Errorf("query %v", q)
		}
		mu.Lock()
		seen = append(seen, q.Get("date_start")+".."+q.Get("date_end"))
		mu.Unlock()
		if q.Get("date_start") == "2025-06-01" {
			w.WriteHeader(http.StatusNotFound) // no rows
			return
		}
		w.Write([]byte(`{"pagination":{"current_page":1,"total_pages":1},"data":[
			{"coldkey":"x","block_number":10,"timestamp":"2026-02-01T23:59:48Z","network":"finney","token":"SN8","transaction_type":null,
			 "debit_amount":null,"credit_amount":null,"extrinsic_id":null,"additional_data":null,"total_balance":"12.5",
			 "token_price_in_usd":"3.25","token_price_in_tao":0.0125,"daily_income":"0.123456789","daily_income_usd":"0.40","date":"2026-02-01"}]}`))
	}))
	defer srv.Close()
	c := New("test-key")
	c.BaseURL = srv.URL
	c.Now = func() time.Time { return d("2026-12-08") }
	rows, err := c.Report(context.Background(), "coldkey-a", fakeKey, "SN8", d("2025-06-01"), d("2026-12-31"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(seen, ",") != "2025-06-01..2025-12-31,2026-01-01..2026-12-31" {
		t.Fatalf("chunks %v", seen)
	}
	if len(rows) != 1 {
		t.Fatalf("rows %d", len(rows))
	}
	r := rows[0]
	if r.Label != "coldkey-a" || r.DailyIncome != 123456789 || r.DailyIncomeUSD != 0.40 || r.TotalBalance != 12_500_000_000 || r.PriceTAO != 0.0125 || r.Date != "2026-02-01" || r.Type != "" {
		t.Fatalf("%+v", r)
	}
}

func TestErrorsRedactColdkey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("bad coldkey " + r.URL.Query().Get("coldkey")))
	}))
	defer srv.Close()
	c := New("k")
	c.BaseURL = srv.URL
	_, err := c.Report(context.Background(), "coldkey-a", fakeKey, "TAO", d("2026-01-01"), d("2026-01-31"))
	if err == nil || strings.Contains(err.Error(), fakeKey) {
		t.Fatalf("err=%v", err)
	}

	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer srv401.Close()
	c.BaseURL = srv401.URL
	_, err = c.Report(context.Background(), "coldkey-a", fakeKey, "TAO", d("2026-01-01"), d("2026-01-31"))
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("err=%v", err)
	}

	// Connection failure: url.Error would include the coldkey.
	c.BaseURL = "http://127.0.0.1:1"
	c.MaxRetries = 0
	c.Sleep = func(time.Duration) {}
	_, err = c.Report(context.Background(), "coldkey-a", fakeKey, "TAO", d("2026-01-01"), d("2026-01-31"))
	if err == nil || strings.Contains(err.Error(), fakeKey) {
		t.Fatalf("err=%v", err)
	}
}

func TestRetryAndCache(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	c := New("k")
	c.BaseURL = srv.URL
	c.Sleep = func(time.Duration) {}
	c.CacheDir = t.TempDir()
	c.Now = func() time.Time { return d("2026-12-08") }
	for i := 0; i < 2; i++ {
		if _, err := c.Report(context.Background(), "a", fakeKey, "TAO", d("2025-01-01"), d("2025-12-31")); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 { // one 429 + one 200; second Report served from cache
		t.Fatalf("calls=%d", calls)
	}
}

func TestActiveTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/tax/active-tokens" || r.URL.Query().Get("coldkey") != fakeKey {
			t.Errorf("%s", r.URL)
		}
		w.Write([]byte(`{"pagination":{},"data":[{"token":"TAO"},{"token":"SN8"},"sn64",{"netuid":3}]}`))
	}))
	defer srv.Close()
	c := New("k")
	c.BaseURL = srv.URL
	got, err := c.ActiveTokens(context.Background(), fakeKey)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "SN3,SN64,SN8,TAO" {
		t.Fatalf("%v", got)
	}
}

func TestParseNano(t *testing.T) {
	cases := map[string]int64{
		"":             0,
		"1":            1_000_000_000,
		"0.00005":      50_000,
		"-2.5":         -2_500_000_000,
		"1e-5":         10_000,
		"0.0000000005": 1, // rounds half away from zero
		"20.0":         20_000_000_000,
	}
	for in, want := range cases {
		got, err := ParseNano(in)
		if err != nil || got != want {
			t.Errorf("%q: got %d err %v want %d", in, got, err, want)
		}
	}
	if _, err := ParseNano("abc"); err == nil {
		t.Error("expected error")
	}
	if FormatNano(-1_500_000_000) != "-1.500000000" {
		t.Error(FormatNano(-1_500_000_000))
	}
}

func TestParseCSVHeaders(t *testing.T) {
	in := "Coldkey,Block number,Timestamp,Network,Token,Transaction type,Debit amount,Credit amount,Extrinsic ID,Additional data,Total balance,Free balance,Staked balance,Locked balance,Reserved balance,Token price in USD,Token price in TAO,Daily income,Daily income USD,Date\n" +
		"wallet,block,2025-02-15T12:00:00.001+00:00,finney,SN8,token_swap,,20.0,ext-1,TAO,,,,,,20.0,0.06,,,\n"
	rows, err := ParseCSV(strings.NewReader(in), "coldkey-a")
	if err != nil {
		t.Fatal(err)
	}
	r := rows[0]
	if r.Type != "token_swap" || r.Credit != 20*Nano || r.Additional != "TAO" || r.PriceUSD != 20 || r.Date != "2025-02-15" || r.ExtrinsicID != "ext-1" {
		t.Fatalf("%+v", r)
	}
}
