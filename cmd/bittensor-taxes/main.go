// Command bittensor-taxes computes US federal and Iowa tax figures for
// Bittensor (TAO / dTAO alpha) activity from Taostats tax reports.
//
// NOT TAX ADVICE. See README.md and docs/TAX_LAW_2026.md.
package main

import (
	"context"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/adamdecaf/bittensor-taxes/internal/estimate"
	"github.com/adamdecaf/bittensor-taxes/internal/ledger"
	"github.com/adamdecaf/bittensor-taxes/internal/pricehistory"
	"github.com/adamdecaf/bittensor-taxes/internal/report"
	"github.com/adamdecaf/bittensor-taxes/internal/taostats"
	"github.com/adamdecaf/bittensor-taxes/internal/tax/federal"
	"github.com/adamdecaf/bittensor-taxes/internal/tax/iowa"
	"github.com/adamdecaf/bittensor-taxes/internal/wallets"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv, time.Now))
}

type config struct {
	walletsPath    string
	year           int
	status         string
	otherIncome    float64
	otherGiven     bool
	w2SSWages      float64
	business       string
	schoolPct      float64
	emsPct         float64
	niitStaking    bool
	dtaoExchange   bool
	deferUntilSale bool
	externalBasis  string
	basisOverrides string
	apiKey         string
	cacheDir       string
	outDir         string
	since          string
	snapshots      string
	extraTokens    string
	csvDir         string
	apiBase        string
}

func run(args []string, stdout, stderr io.Writer, getenv func(string) string, now func() time.Time) (code int) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintln(stderr, "error:", wallets.Redact(fmt.Sprint(r)))
			code = 1
		}
	}()
	var c config
	fs := flag.NewFlagSet("bittensor-taxes", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&c.walletsPath, "wallets", "wallets.json", "wallet map JSON {\"wallets\":[{\"label\",\"coldkey\",\"business\"}]} (gitignored)")
	fs.IntVar(&c.year, "year", 2026, "tax year")
	fs.StringVar(&c.status, "filing-status", "single", "single|mfj|mfs|hoh")
	fs.Float64Var(&c.otherIncome, "other-income", 0, "non-Bittensor ordinary income in AGI (USD)")
	fs.Float64Var(&c.w2SSWages, "w2-ss-wages", 0, "W-2 Social Security wages (USD), for SE wage-base cap")
	fs.StringVar(&c.business, "business", "", "comma-separated wallet labels treated as a trade or business (Schedule C + SE tax)")
	fs.Float64Var(&c.schoolPct, "school-surtax", 0, "Iowa school district surtax percent (0-20)")
	fs.Float64Var(&c.emsPct, "ems-surtax", 0, "Iowa EMS surtax percent")
	fs.BoolVar(&c.niitStaking, "niit-staking", true, "include investment staking income in NIIT net investment income")
	fs.BoolVar(&c.dtaoExchange, "dtao-stake-as-exchange", true, "treat TAO<->alpha swaps as taxable exchanges")
	fs.BoolVar(&c.deferUntilSale, "defer-until-sale", false, "ILLUSTRATION ONLY: no income until sale (not the IRS position)")
	fs.StringVar(&c.externalBasis, "external-basis", "zero", "basis for transfers from untracked addresses: zero|fmv")
	fs.StringVar(&c.basisOverrides, "basis-overrides", "", "CSV: label,token,date,quantity,basis_usd,acquired_date")
	fs.StringVar(&c.apiKey, "apikey", "", "Taostats API key (or env TAOSTATS_API_KEY); never written to disk")
	fs.StringVar(&c.cacheDir, "cache-dir", ".cache/taostats", "cache for raw API responses (gitignored; contains addresses)")
	fs.StringVar(&c.outDir, "out", "", "directory for CSV output")
	fs.StringVar(&c.since, "since", "2025-01-01", "fetch history from this day so lots carry basis into --year")
	fs.StringVar(&c.snapshots, "snapshots", ".cache/snapshots", "directory of saved account snapshots <label>.json (estimate mode, token discovery)")
	fs.StringVar(&c.extraTokens, "tokens", "", "extra tokens to fetch for every wallet, e.g. SN8,SN64")
	fs.StringVar(&c.csvDir, "csv-dir", "", "offline: read Taostats CSV exports named tax-report-<label>-<TOKEN>-<start>-<end>.csv")
	fs.StringVar(&c.apiBase, "api-base", taostats.DefaultBaseURL, "Taostats API base URL")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "other-income" {
			c.otherGiven = true
		}
	})
	if c.apiKey == "" {
		c.apiKey = getenv("TAOSTATS_API_KEY")
	}
	status, err := federal.ParseStatus(c.status)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	if c.externalBasis != "zero" && c.externalBasis != "fmv" {
		fmt.Fprintln(stderr, "error: --external-basis must be zero or fmv")
		return 2
	}
	if c.schoolPct < 0 || c.schoolPct > 20 {
		fmt.Fprintln(stderr, "error: --school-surtax must be 0-20")
		return 2
	}
	if c.year != 2026 {
		fmt.Fprintf(stderr, "warning: tax tables are for 2026; --year %d uses 2026 tables\n", c.year)
	}
	since, err := time.Parse("2006-01-02", c.since)
	if err != nil {
		fmt.Fprintln(stderr, "error: --since:", err)
		return 2
	}
	today := now().UTC()
	yearEnd := time.Date(c.year, 12, 31, 0, 0, 0, 0, time.UTC)
	end := yearEnd
	if today.Before(end) {
		end = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	}
	asOf := end.Format("2006-01-02")

	var ws []wallets.Wallet
	if c.csvDir == "" || fileExists(c.walletsPath) {
		ws, err = wallets.Load(c.walletsPath)
		if err != nil {
			fmt.Fprintln(stderr, "error:", wallets.Redact(err.Error()))
			return 1
		}
	}

	ctx := context.Background()
	var rows []taostats.Row
	estimateMode := false
	switch {
	case c.csvDir != "":
		rows, err = loadCSVDir(c.csvDir, stderr)
		if err != nil {
			fmt.Fprintln(stderr, "error:", wallets.Redact(err.Error()))
			return 1
		}
		ws = mergeCSVLabels(ws, rows)
	case c.apiKey != "":
		rows, err = fetchAll(ctx, c, ws, since, end, stderr)
		if err != nil {
			fmt.Fprintln(stderr, "error:", wallets.Redact(err.Error()))
			return 1
		}
	default:
		estimateMode = true
	}
	if err := wallets.ApplyBusiness(ws, c.business); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	biz := map[string]bool{}
	var bizLabels []string
	for _, w := range ws {
		if w.Business {
			biz[w.Label] = true
			bizLabels = append(bizLabels, w.Label)
		}
	}

	rep := &report.Report{
		Year: c.year, Status: status, Estimate: estimateMode,
		OtherIncomeGiven: c.otherGiven, OtherIncome: c.otherIncome, W2SSWages: c.w2SSWages,
		NIITStaking: c.niitStaking, DTaoExchange: c.dtaoExchange, DeferUntilSale: c.deferUntilSale,
		ExternalBasis: c.externalBasis, SchoolPct: c.schoolPct, EMSPct: c.emsPct, Business: bizLabels, AsOf: asOf,
	}

	exit := 0
	if estimateMode {
		fmt.Fprintln(stderr, "No TAOSTATS_API_KEY: ESTIMATE mode from snapshots in", c.snapshots)
		taoUSD := func(d time.Time) (float64, bool) {
			p, _, ok := pricehistory.PriceOnOrBefore(d.Format("2006-01-02"), 7)
			return p, ok
		}
		for _, w := range ws {
			path := filepath.Join(c.snapshots, w.Label+".json")
			s, err := estimate.LoadSnapshot(path)
			if err != nil {
				fmt.Fprintf(stderr, "warning: %s: no usable snapshot (%s)\n", w.Label, wallets.Redact(err.Error()))
				continue
			}
			ps, err := estimate.Estimate(w.Label, s, c.year, taoUSD)
			if err != nil {
				fmt.Fprintf(stderr, "warning: %s: %s\n", w.Label, wallets.Redact(err.Error()))
				continue
			}
			if len(ps) == 0 {
				fmt.Fprintf(stderr, "warning: %s: snapshot has no staked positions; YTD income not estimated (prior transfers-out unknown)\n", w.Label)
			}
			rep.Positions = append(rep.Positions, ps...)
		}
	} else {
		overrides, err := loadOverrides(c.basisOverrides)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 2
		}
		res, perr := ledger.Process(rows, ledger.Options{
			Business: biz, DTaoStakeAsExchange: c.dtaoExchange, DeferUntilSale: c.deferUntilSale,
			ExternalBasis: c.externalBasis, Overrides: overrides,
			TAOPrice: func(day string) (float64, bool) {
				p, _, ok := pricehistory.PriceOnOrBefore(day, 3)
				return p, ok
			},
		})
		var ute *ledger.UnknownTypeError
		if errors.As(perr, &ute) {
			fmt.Fprintln(stderr, "HARD DATA GAP:", perr)
			exit = 3
		} else if perr != nil {
			fmt.Fprintln(stderr, "error:", perr)
			return 1
		}
		rep.Result = res
		rep.Summary = res.Summarize(c.year)
		rep.Harvest = res.Harvest(asOf, func() (string, float64) { return pricehistory.Latest() })
	}

	inv, bizNet := rep.BittensorOrdinary()
	in := federal.Input{Status: status, OtherOrdinary: c.otherIncome, W2SSWages: c.w2SSWages,
		InvestmentIncome: inv, BusinessNet: bizNet, NIITIncludesStaking: c.niitStaking}
	if !estimateMode {
		in.ShortTerm, in.LongTerm = rep.Summary.ShortTermGain, rep.Summary.LongTermGain
	}
	rep.Federal, _ = federal.Compute(in)
	rep.FederalBase, _ = federal.Compute(federal.Input{Status: status, OtherOrdinary: c.otherIncome, W2SSWages: c.w2SSWages, NIITIncludesStaking: c.niitStaking})
	rep.Iowa = iowa.Compute(rep.Federal.Taxable, c.schoolPct, c.emsPct)
	rep.IowaBase = iowa.Compute(rep.FederalBase.Taxable, c.schoolPct, c.emsPct)

	report.WriteText(stdout, rep)

	if c.outDir != "" {
		if estimateMode {
			fmt.Fprintln(stderr, "ESTIMATE mode: refusing to write Form 8949-shaped CSVs; writing estimate-income.csv only.")
		}
		files, err := report.WriteCSVs(c.outDir, rep)
		if err != nil {
			fmt.Fprintln(stderr, "error writing CSVs:", err)
			return 1
		}
		for _, f := range files {
			fmt.Fprintln(stderr, "wrote", f)
		}
	}
	return exit
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// fetchAll pulls every token's history for every wallet. Token discovery:
// /v1/tax/active-tokens if it works, then saved snapshot netuids, --tokens,
// and any SNn referenced by swap rows (repeated until no new tokens).
func fetchAll(ctx context.Context, c config, ws []wallets.Wallet, since, end time.Time, stderr io.Writer) ([]taostats.Row, error) {
	cl := taostats.New(c.apiKey)
	cl.BaseURL = c.apiBase
	cl.CacheDir = c.cacheDir
	activeOK := true
	var all []taostats.Row
	for _, w := range ws {
		tokens := map[string]bool{"TAO": true}
		if activeOK {
			at, err := cl.ActiveTokens(ctx, w.Coldkey)
			if errors.Is(err, taostats.ErrUnauthorized) {
				return nil, err
			}
			if err != nil {
				fmt.Fprintf(stderr, "note: active-tokens unavailable (%s); discovering tokens from swaps/snapshots\n", wallets.Redact(err.Error()))
				activeOK = false
			}
			for _, t := range at {
				tokens[t] = true
			}
		}
		if s, err := estimate.LoadSnapshot(filepath.Join(c.snapshots, w.Label+".json")); err == nil {
			for _, n := range s.Netuids() {
				tokens["SN"+strconv.Itoa(n)] = true
			}
		}
		for _, t := range strings.Split(c.extraTokens, ",") {
			if t = taostats.NormalizeToken(t); t != "" {
				tokens[t] = true
			}
		}
		delete(tokens, "SN0")
		fetched := map[string]bool{}
		for {
			next := ""
			for _, t := range sortedKeys(tokens) {
				if !fetched[t] {
					if t == "TAO" || next == "" {
						next = t
					}
					if t == "TAO" {
						break
					}
				}
			}
			if next == "" {
				break
			}
			fetched[next] = true
			fmt.Fprintf(stderr, "fetching %s %s %s..%s\n", w.Label, next, since.Format("2006-01-02"), end.Format("2006-01-02"))
			rows, err := cl.Report(ctx, w.Label, w.Coldkey, next, since, end)
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				if r.Type == "token_swap" {
					if t := taostats.NormalizeToken(r.Additional); t != "" && t != "SN0" {
						tokens[t] = true
					}
				}
			}
			all = append(all, rows...)
		}
	}
	return all, nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var csvName = regexp.MustCompile(`^tax-report-(.+)-(TAO|SN\d+)-\d{4}-\d{2}-\d{2}-\d{4}-\d{2}-\d{2}\.csv$`)

func loadCSVDir(dir string, stderr io.Writer) ([]taostats.Row, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var all []taostats.Row
	n := 0
	for _, e := range entries {
		m := csvName.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		label := m[1]
		if wallets.LooksLikeSS58(label) {
			return nil, fmt.Errorf("%s: rename CSV files to use a wallet label, not an address", wallets.Redact(e.Name()))
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		rows, err := taostats.ParseCSV(f, label)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", wallets.Redact(e.Name()), err)
		}
		all = append(all, rows...)
		n++
	}
	if n == 0 {
		return nil, fmt.Errorf("no tax-report-<label>-<TOKEN>-<start>-<end>.csv files in %s", dir)
	}
	fmt.Fprintf(stderr, "loaded %d CSV files (%d rows)\n", n, len(all))
	return all, nil
}

// mergeCSVLabels adds labels seen in CSV files that are not in wallets.json.
func mergeCSVLabels(ws []wallets.Wallet, rows []taostats.Row) []wallets.Wallet {
	have := map[string]bool{}
	for _, w := range ws {
		have[w.Label] = true
	}
	for _, r := range rows {
		if !have[r.Label] {
			have[r.Label] = true
			ws = append(ws, wallets.Wallet{Label: r.Label})
		}
	}
	return ws
}

func loadOverrides(path string) ([]ledger.BasisOverride, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cr := csv.NewReader(f)
	cr.FieldsPerRecord = -1
	recs, err := cr.ReadAll()
	if err != nil {
		return nil, err
	}
	var out []ledger.BasisOverride
	for i, r := range recs {
		if i == 0 && len(r) > 0 && strings.EqualFold(strings.TrimSpace(r[0]), "label") {
			continue
		}
		if len(r) < 5 {
			return nil, fmt.Errorf("basis-overrides line %d: want label,token,date,quantity,basis_usd[,acquired_date]", i+1)
		}
		qty, err := taostats.ParseNano(r[3])
		if err != nil {
			return nil, fmt.Errorf("basis-overrides line %d: %w", i+1, err)
		}
		basis, err := strconv.ParseFloat(strings.TrimSpace(r[4]), 64)
		if err != nil {
			return nil, fmt.Errorf("basis-overrides line %d: %w", i+1, err)
		}
		o := ledger.BasisOverride{Label: strings.TrimSpace(r[0]), Token: strings.TrimSpace(r[1]), Date: strings.TrimSpace(r[2]), Qty: qty, BasisUSD: basis}
		if len(r) > 5 {
			o.Acquired = strings.TrimSpace(r[5])
		}
		out = append(out, o)
	}
	return out, nil
}
