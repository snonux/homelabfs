package record

import (
	"reflect"
	"strings"
	"testing"
)

func aChoice(t testing.TB) ReportChoice {
	return ReportChoice{Look: fixtureUUID(1), Survey: stepHash(2), Successor: normalFixture(t).Authority, Agreed: new(chosen())}
}

func chosen() ReportChosen {
	return ReportChosen{Through: 3, Cut: stepHash(3), Recovery: stepHash(4), History: stepHash(5), Ledger: stepHash(6)}
}

// Both records come back as they were, and no part of one is taken.
func TestReportChoice(t *testing.T) {
	first := aChoice(t)
	first.Agreed = nil
	for _, c := range []ReportChoice{aChoice(t), first} {
		raw, err := EncodeReportChoice(c)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeReportChoice(raw); err != nil || !reflect.DeepEqual(got, c) {
			t.Fatalf("%+v, %v", got, err)
		}
		for n := range raw {
			if _, err := DecodeReportChoice(raw[:n]); err == nil {
				t.Fatalf("%d of %d bytes are taken", n, len(raw))
			}
		}
	}
	there, ends := chosen(), ReportChosen{Ends: "frontier", Why: "nobody knows"}
	there.At = &NormalRef{Stream: reportStream(), Sequence: 3, Kind: NormalRecoveryKind, SHA256: stepHash(7), Creator: Launch{fixtureUUID(9), fixtureUUID(10)}}
	for _, c := range []ReportChosen{chosen(), there, ends} {
		raw, err := EncodeReportChosen(c)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeReportChosen(raw); err != nil || !reflect.DeepEqual(got, c) {
			t.Fatalf("%+v, %v", got, err)
		}
		if _, err := DecodeReportChosen(append(raw, 0)); err == nil {
			t.Fatal("a byte too many is taken")
		}
	}
}

// Half a choice, or one beside an end, is refused at both ends.
func TestReportChoiceLimits(t *testing.T) {
	for want, edit := range map[string]func(*ReportChosen){
		"neither":     func(c *ReportChosen) { c.Cut = Hash{} },
		"neither a":   func(c *ReportChosen) { c.Recovery = Hash{} },
		"neither a w": func(c *ReportChosen) { c.History = Hash{} },
		"nor an end":  func(c *ReportChosen) { c.Ledger = Hash{} },
		"whole":       func(c *ReportChosen) { c.Why = "for nothing" },
		"whole ":      func(c *ReportChosen) { c.Damaged = true },
		"beside":      func(c *ReportChosen) { c.Ends = "frontier" },
		"no recovery": func(c *ReportChosen) {
			c.At = &NormalRef{Stream: reportStream(), Sequence: 3, Kind: NormalGrantKind, SHA256: stepHash(7), Creator: Launch{fixtureUUID(9), fixtureUUID(10)}}
		},
		"plain":  func(c *ReportChosen) { *c = ReportChosen{Ends: "a\nb"} },
		"length": func(c *ReportChosen) { *c = ReportChosen{Ends: strings.Repeat("e", 129)} },
	} {
		c := chosen()
		edit(&c)
		if _, err := EncodeReportChosen(c); err == nil || !strings.Contains(err.Error(), strings.TrimSpace(want)) {
			t.Errorf("%s out: %v", want, err)
		}
		if _, err := DecodeReportChosen(plain(nil, reflect.ValueOf(c))); err == nil {
			t.Errorf("%s in: it is taken", want)
		}
	}
	for want, edit := range map[string]func(*ReportChoice){
		"survey": func(c *ReportChoice) { c.Survey = Hash{} },
		"agree":  func(c *ReportChoice) { *c.Agreed = ReportChosen{Ends: "frontier"} },
		"whole":  func(c *ReportChoice) { c.Agreed.Cut = Hash{} },
		"":       func(c *ReportChoice) { c.Successor.OwnerPartner = c.Successor.Sequencer },
	} {
		c := aChoice(t)
		edit(&c)
		if _, err := EncodeReportChoice(c); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s out: %v", want, err)
		}
		if _, err := DecodeReportChoice(plain(nil, reflect.ValueOf(c))); err == nil {
			t.Errorf("%s in: it is taken", want)
		}
	}
}
