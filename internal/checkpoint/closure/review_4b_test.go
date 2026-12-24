package closure

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/simtest"
)

// Each kind of phase slot is refused in a manifest, also when no stream shows its grant:
// as the grant of a mapped slot and as an unresolved one.
func TestReviewAManifestNamesNoPhaseGrant(t *testing.T) {
	w := simtest.New(t, 1)
	w.Submit(simtest.NodeC, "w1", write("XY"))
	w.Run()
	v := simView(t, w)
	for kind := uint16(record.TxnSessionKind); kind <= record.TxnCompleteKind; kind++ {
		if !txnRange(kind) {
			t.Fatalf("kind %d is not in the range", kind)
		}
		for _, mapped := range []bool{true, false} {
			m, err := Capture(v, simMeta())
			if err != nil {
				t.Fatal(err)
			}
			in := Inputs{Authority: v.Authority, Promise: m.Promise}
			for _, s := range v.Streams {
				in.Required = append(in.Required, s.Stream)
			}
			if err := Verify(m, in); err != nil {
				t.Fatal(err)
			}
			if mapped {
				m.Slots[0].Grant.Kind = kind
			} else {
				ref := m.Slots[0].Grant
				ref.Kind = kind
				m.Unresolved = append(m.Unresolved, ref)
			}
			var refusal *Refusal
			if err := Verify(m, in); !errors.As(err, &refusal) {
				t.Fatalf("kind %d, mapped %v: %v", kind, mapped, err)
			}
		}
	}
}
