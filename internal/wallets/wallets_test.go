package wallets

import (
	"fmt"
	"strings"
	"testing"
)

// Synthetic, obviously fake keys with a valid shape. Built at runtime so the
// source never contains an address-shaped literal.
var (
	fakeA = "5" + strings.Repeat("A", 47)
	fakeB = "5" + strings.Repeat("B", 47)
)

func TestParse(t *testing.T) {
	ws, err := Parse([]byte(`{"wallets":[{"label":"coldkey-a","coldkey":"` + fakeA + `"},{"label":"coldkey-b","coldkey":"` + fakeB + `","business":true}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 2 || ws[0].Label != "coldkey-a" || !ws[1].Business {
		t.Fatalf("%+v", ws)
	}
	for _, s := range []string{fmt.Sprint(ws[0]), fmt.Sprintf("%v %+v %#v %s", ws, ws, ws, ws)} {
		if strings.Contains(s, fakeA) || strings.Contains(s, fakeB) {
			t.Fatalf("coldkey leaked in %q", s)
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := []string{
		`{"wallets":[]}`,
		`{"wallets":[{"label":"","coldkey":"` + fakeA + `"}]}`,
		`{"wallets":[{"label":"x","coldkey":"nope"}]}`,
		`{"wallets":[{"label":"x","coldkey":"` + fakeA + `"},{"label":"x","coldkey":"` + fakeB + `"}]}`,
		`{"wallets":[{"label":"x","coldkey":"` + fakeA + `"},{"label":"y","coldkey":"` + fakeA + `"}]}`,
		`{"wallets":[{"label":"` + fakeB + `","coldkey":"` + fakeA + `"}]}`,
	}
	for _, c := range cases {
		_, err := Parse([]byte(c))
		if err == nil {
			t.Errorf("expected error for %s", c)
			continue
		}
		if strings.Contains(err.Error(), fakeA) || strings.Contains(err.Error(), fakeB) {
			t.Errorf("error leaked key: %v", err)
		}
	}
}

func TestRedactAndBusiness(t *testing.T) {
	s := Redact("GET /x?coldkey=" + fakeA + "&y=1")
	if strings.Contains(s, fakeA) || !strings.Contains(s, "<redacted>") {
		t.Fatal(s)
	}
	ws := []Wallet{{Label: "a", Coldkey: fakeA}, {Label: "b", Coldkey: fakeB}}
	if err := ApplyBusiness(ws, "b, "); err != nil || ws[0].Business || !ws[1].Business {
		t.Fatalf("%v %+v", err, ws)
	}
	if err := ApplyBusiness(ws, "nope"); err == nil {
		t.Fatal("expected error")
	}
}
