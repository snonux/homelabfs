package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// The reviewer's first probe (review ib5, B1): the checkpoint lists a grant as
// unresolved until this node's choice is in the stream, and nothing is trimmed
// before that. Retention is switched on inside the reserve; the choice must
// still be taken, and then the stream is trimmed.
func TestRetentionChoiceResolvesGrantInsideReserve(t *testing.T) {
	limit := segment.OriginLimits{Instance: segment.Limits{Segments: 34, Bytes: 64 << 10}, Instances: 2}
	f := newGCFixtureLimits(t, 38, 37, limit)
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
	b, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: 39, Operation: id(98), Creator: self, Payload: record.OriginChoice{
		Grant: target, Slot: record.OrderedSlot{Authority: h, Sequencer: testAuthorityValue().Sequencer, Serial: 2}, Choice: 2,
		Fragment: []record.NormalRef{{Stream: s, Sequence: 38, Creator: self, Kind: record.NormalFragmentKind, SHA256: sha256.Sum256([]byte("fragment"))}}}})
	if err != nil {
		t.Fatal(err)
	}
	f.append.Lock()
	_, err = f.src.Append(context.Background(), b)
	f.frames[39] = b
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

// The peers follow the installed authority: none installed, a failed install
// included, means unknown and no new work; every install names them anew
// (review round 3, B1).
func TestRetentionPeersFollowAuthority(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	cfg, _ := setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.AuthorityFile = filepath.Join(t.TempDir(), "not-installed")
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	reserve := func() segment.ReserveState {
		o, _ := n.RetentionObservation()
		return o.Reserve
	}
	if st := reserve(); !st.PeersUnknown || !st.Full {
		t.Fatalf("no authority: %+v", st)
	}
	f.append.Lock()
	err = f.appendOne()
	f.append.Unlock()
	if !errors.Is(err, segment.ErrNoRoom) {
		t.Fatalf("new work without an authority: %v", err)
	}
	a := testAuthorityValue()
	if err := n.promiseStartup(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if err := n.repl.Install(a); err != nil {
		t.Fatal(err)
	}
	if st := reserve(); st.PeersUnknown || st.Full || st.Peers != 2 || st.Checkpoints != 16 {
		t.Fatalf("installed: %+v", st)
	}
	f.write(1)
	a.Admitted = append(a.Admitted, id(5))
	if err := n.repl.Install(a); err != nil {
		t.Fatal(err)
	}
	if st := reserve(); st.Peers != 3 || st.Checkpoints != 24 {
		t.Fatalf("a node joined S: %+v", st)
	}
	a.Sequencer = n.repl.local // this node serves reads now
	if err := n.repl.Install(a); err != nil {
		t.Fatal(err)
	}
	broken := ReadSourceFunc(func(record.NormalAuthority) (sequencer.ReadConfig, error) {
		return sequencer.ReadConfig{}, errInjected
	})
	unknown := func(what string, err error) {
		t.Helper()
		if st := reserve(); !errors.Is(err, errInjected) || !st.PeersUnknown || !st.Full {
			t.Fatalf("%s: %v, %+v", what, err, st)
		}
	}
	unknown("attached reads fail", n.repl.AttachReads(broken))
	if err := n.repl.Install(testAuthorityValue()); err != nil || reserve().PeersUnknown {
		t.Fatalf("installed again: %v, %+v", err, reserve())
	}
	unknown("install fails", n.repl.Install(a))
}
