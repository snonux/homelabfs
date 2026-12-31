package record

import (
	"bytes"
	"math/rand/v2"
	"testing"
)

// The last fields of facts are left out from the end (the second look of docs/reviews/REVIEW-ad5-seal-and-room.md). Whatever bytes come, what is taken has one form: it
// is encoded to the very bytes that came. And no number that is taken lets a sum over both nodes come round.
func TestReviewSecondLookFactsHaveOneForm(t *testing.T) {
	_, back := stepHeader()
	f := factsOf(t)
	f.Asks = AsksLast
	whole := func(body []byte) []byte { return orderEnvelope(byte(ControlTakeoverFactsKind), back, body) }
	head := len(whole(nil)) - 4
	forms := [][]byte{}
	for _, x := range []struct {
		seen  *SeenActivation
		space *FactsSpace
	}{{nil, nil}, {nil, &FactsSpace{}}, {nil, &FactsSpace{Places: []FactsPlace{{PlaceJournals, 5, 6}, {PlaceBeside, 7, 8}}, Slots: 9, Report: 10, Journals: []JournalWork{{reportStream(), 11}}}},
		{&SeenActivation{Attempt: fixtureUUID(1), Authority: Hash{1}, Manifest: Hash{2}, Revision: 7, Sequencer: Launch{fixtureUUID(2), fixtureUUID(3)}, Partner: Launch{fixtureUUID(4), fixtureUUID(5)}, Lineage: []Hash{{3}}}, &FactsSpace{Slots: 1}}} {
		f.Activated, f.Space = x.seen, x.space
		raw, err := EncodeControl(NormalControl{back, f})
		if err != nil {
			t.Fatal(err)
		}
		forms = append(forms, raw[head:len(raw)-4]) // without the header and the sum behind it
	}
	r, taken, other := rand.New(rand.NewPCG(1, 2)), 0, 0
	tail := len(forms[0]) - 1 // from Asks on
	for i := range 200000 {
		b := bytes.Clone(forms[i%len(forms)])
		switch r.IntN(4) {
		case 0:
			b = b[:tail+r.IntN(len(b)-tail+1)]
		case 1:
			b = append(b, make([]byte, 1+r.IntN(3))...)
		}
		if n := len(b) - tail; n > 0 && r.IntN(3) > 0 {
			b[tail+r.IntN(n)] = []byte{0, 1, 2, 3, 0xff}[r.IntN(5)]
		}
		got, err := DecodeControl(whole(b))
		if err != nil {
			continue
		}
		if taken++; !bytes.Equal(b, forms[i%len(forms)]) {
			other++
		}
		again, err := EncodeControl(got)
		if err != nil || !bytes.Equal(again, whole(b)) {
			t.Fatalf("two forms: %v\n%x\n%x", err, b[tail:], again[head+tail:])
		}
		if s := got.Payload.(TakeoverFacts).Space; s != nil {
			sum := s.Report
			for _, p := range s.Places {
				sum = max(sum, p.Wants)
			}
			for _, j := range s.Journals {
				sum = max(sum, j.Bytes)
			}
			if sum > 1<<50 || s.Slots > 1<<40 {
				t.Fatalf("%+v", s)
			}
		}
	}
	if t.Logf("%d taken, %d of them changed", taken, other); other < 1000 {
		t.Fatal("too few")
	}
}
