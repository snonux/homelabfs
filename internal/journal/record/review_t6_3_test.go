package record

import (
	"errors"
	"math/rand/v2"
	"testing"
)

// C24: whatever is in an error, StepDetail makes a refusal of it that the codec takes, and that
// comes back as it was. C21: only a pair of this version is known.
func TestReviewT63DetailAlwaysEncodes(t *testing.T) {
	_, back := stepHeader()
	rnd := rand.New(rand.NewPCG(6, 3))
	pieces := []string{"\n", "\r\n", "\x00", "\x7f", "\u0085", "\u2028", "\u202e", "\ufffd", "\xff", "\xe2\x82", "€", "😀", "a", " ", "; ", "..."}
	for range 200_000 {
		var text []byte
		for n := rnd.IntN(8); n > 0; n-- {
			piece := pieces[rnd.IntN(len(pieces))]
			for k := rnd.IntN(1 << rnd.IntN(11)); k >= 0; k-- {
				text = append(text, piece...)
			}
		}
		r := stepRefusal(StepPerson, StepPersonDamage)
		r.Detail = StepDetail(errors.New(string(text)))
		b, err := EncodeControl(NormalControl{back, r})
		if err != nil {
			t.Fatalf("%q gives %q: %v", text, r.Detail, err)
		}
		if c, err := DecodeControl(b); err != nil || c.Payload.(StepRefusal).Detail != r.Detail {
			t.Fatalf("%q: %v", r.Detail, err)
		}
	}
	last := map[uint8]uint16{StepBusy: 0, StepNotYet: 5, StepNever: 10, StepPerson: 15, StepOtherLaunch: 0}
	for verdict := range 256 {
		for reason := range uint16(300) {
			most, ours := last[uint8(verdict)]
			want := ours && reason <= most && (reason == 0) == (most == 0)
			v, n, known := StepRefusal{Verdict: uint8(verdict), Reason: reason}.Read()
			own := want || verdict == int(StepNever) // since slice 6c an unknown reason is no wait
			if known != want || !own && (v != StepPerson || n != 0) || own && (v != uint8(verdict) || n != reason) {
				t.Fatalf("%d, %d is read as %d, %d, known %v", verdict, reason, v, n, known)
			}
		}
	}
}
