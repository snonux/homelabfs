package normalnode

import (
	"context"
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The reviewer's first probe (review ib5, B1): the checkpoint lists a grant as
// unresolved until this node's choice is in the stream, and nothing is trimmed
// before that. Retention is switched on inside the reserve; the choice must
// still be taken, and then the stream is trimmed.
func TestRetentionChoiceResolvesGrantInsideReserve(t *testing.T) {
	limit := segment.OriginLimits{Instance: segment.Limits{Segments: 20, Bytes: 64 << 10}, Instances: 2}
	f := newGCFixtureLimits(t, 30, 29, limit)
	var chosen bool // guarded by the lease holder's lock
	var grant record.NormalRef
	f.leases.edit = func(m *record.ClosureCheckpoint, _ *RetentionEvidence) {
		grant = *m.Sources[1].Last
		grant.Sequence, grant.Kind = 5, record.NormalGrantKind
		if chosen {
			return
		}
		m.Sources[1].Through, m.Sources[1].Last = 5, &grant
		m.IssuedThrough, m.Unresolved = 2, []record.NormalRef{grant}
		m.Results, m.Graph = []record.ResultObservation{{Grant: grant, State: 1}}, []record.RecoveryNode{{Frame: grant}}
	}
	n := f.start(t)
	o := waitGC(t, n, func(o RetentionObservation) bool { return o.Passes >= 3 && len(o.Blocked) > 0 })
	f.wantIntact("unresolved grant")
	h, err := record.NormalAuthorityHash(testAuthorityValue())
	if err != nil {
		t.Fatal(err)
	}
	var target record.NormalRef
	f.leases.set(func(*gcLeases) { target = grant })
	s := deliveryStream(id(2))
	self := record.Launch{Node: id(2), Incarnation: id(99)}
	b, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: 31, Operation: id(98), Creator: self, Payload: record.OriginChoice{
		Grant: target, Slot: record.OrderedSlot{Authority: h, Sequencer: testAuthorityValue().Sequencer, Serial: 2}, Choice: 2,
		Fragment: []record.NormalRef{{Stream: s, Sequence: 30, Creator: self, Kind: record.NormalFragmentKind, SHA256: sha256.Sum256([]byte("fragment"))}}}})
	if err != nil {
		t.Fatal(err)
	}
	f.append.Lock()
	_, err = f.src.Append(context.Background(), b)
	f.frames[31] = b
	f.append.Unlock()
	if err != nil {
		t.Fatalf("the choice that resolves the grant: %v", err)
	}
	f.leases.set(func(*gcLeases) { chosen = true })
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
	if !o.Reserve.Full || o.Reserve.Withheld != 16 {
		t.Fatalf("reserve %+v", o.Reserve)
	}
	f.write(1) // new work goes on
	// The observation shows the reserve as it is now, not as the start had it.
	if o, _ := n.RetentionObservation(); o.Reserve.Full || o.Reserve != f.src.Reserve() {
		t.Fatalf("reserve %+v after the trim", o.Reserve)
	}
}
