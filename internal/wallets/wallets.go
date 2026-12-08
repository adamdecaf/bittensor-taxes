// Package wallets loads the private label -> coldkey map.
//
// Coldkeys must never be printed. Everything outside this package refers to
// wallets by Label. Use Redact on any string that might contain an address.
package wallets

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// Wallet is one coldkey the taxpayer controls.
type Wallet struct {
	Label    string `json:"label"`
	Coldkey  string `json:"coldkey"`
	Business bool   `json:"business,omitempty"`
}

// String never includes the coldkey.
func (w Wallet) String() string { return w.Label }

// GoString never includes the coldkey (covers %#v).
func (w Wallet) GoString() string { return fmt.Sprintf("wallets.Wallet{Label:%q}", w.Label) }

type file struct {
	Wallets []Wallet `json:"wallets"`
}

var ss58 = regexp.MustCompile(`\b5[1-9A-HJ-NP-Za-km-z]{47}\b`)

// LooksLikeSS58 reports whether s has the shape of a substrate SS58 address.
func LooksLikeSS58(s string) bool { return ss58.MatchString(s) && len(s) == 48 }

// Redact replaces anything shaped like an SS58 address with "<redacted>".
func Redact(s string) string { return ss58.ReplaceAllString(s, "<redacted>") }

// RedactErr returns an error whose message has addresses redacted.
func RedactErr(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(Redact(err.Error()))
}

// Load reads a wallets.json file.
func Load(path string) ([]Wallet, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Parse decodes and validates wallets.json content.
func Parse(b []byte) ([]Wallet, error) {
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, RedactErr(fmt.Errorf("wallets: %w", err))
	}
	if len(f.Wallets) == 0 {
		return nil, errors.New("wallets: no wallets listed")
	}
	seenLabel := map[string]bool{}
	seenKey := map[string]string{}
	for i, w := range f.Wallets {
		w.Label = strings.TrimSpace(w.Label)
		w.Coldkey = strings.TrimSpace(w.Coldkey)
		f.Wallets[i] = w
		if w.Label == "" {
			return nil, fmt.Errorf("wallets: entry %d has no label", i)
		}
		if LooksLikeSS58(w.Label) {
			return nil, fmt.Errorf("wallets: entry %d label looks like an address; use a nickname", i)
		}
		if seenLabel[w.Label] {
			return nil, fmt.Errorf("wallets: duplicate label %q", w.Label)
		}
		seenLabel[w.Label] = true
		if !LooksLikeSS58(w.Coldkey) {
			return nil, fmt.Errorf("wallets: %q coldkey is not an SS58 address", w.Label)
		}
		if other, ok := seenKey[w.Coldkey]; ok {
			return nil, fmt.Errorf("wallets: %q and %q share a coldkey", other, w.Label)
		}
		seenKey[w.Coldkey] = w.Label
	}
	return f.Wallets, nil
}

// ApplyBusiness marks labels (comma separated) as business wallets. Unknown
// labels are an error.
func ApplyBusiness(ws []Wallet, labels string) error {
	for _, l := range strings.Split(labels, ",") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		found := false
		for i := range ws {
			if ws[i].Label == l {
				ws[i].Business = true
				found = true
			}
		}
		if !found {
			return fmt.Errorf("--business: unknown label %q", l)
		}
	}
	return nil
}
