package normalnode

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Attach the same config twice. Opting in on one node must not set the
// caller's role bit, or affect a later start through the old path.
func TestReviewSnapshotReserveScope(t *testing.T) {
	w, _ := newRoleWorld(t, 9078)
	n := w.nodes[roleA]
	cfg := n.r.roles.cfg
	makeRepl := func() *Replication {
		r, err := NewReplication(n.launch, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	o := ReplicationConfig{Roles: &cfg, Checkpoints: &CheckpointOptions{FromCatchUp: true}}
	base := cfg.Journals.(SegmentJournals)
	for _, js := range []Journals{base, (*SharedJournals)(nil)} {
		cfg.Journals = js
		if err := attachConfigured(makeRepl(), o); err == nil || !strings.Contains(err.Error(), "shared journals") {
			t.Fatalf("bad journal %T: %v", js, err)
		}
	}
	cfg.Journals = NewSharedJournals(base.Backend, sharedLimits)
	r := makeRepl()
	if err := attachConfigured(r, o); err != nil || !r.roles.cfg.reserveSnapshots || cfg.reserveSnapshots {
		t.Fatalf("opt in: %v", err)
	}
	o.Checkpoints = &CheckpointOptions{}
	old := makeRepl()
	if err := attachConfigured(old, o); err != nil || old.roles.cfg.reserveSnapshots {
		t.Fatalf("legacy: %v", err)
	}
}

func reviewSnapshotRequest(t *testing.T, w *simWorld, j *SharedJournal) error {
	t.Helper()
	p := record.SnapshotBarrier{Closure: w.authority.Closure, Set: id(99), Phase: record.SnapshotRequested, Request: record.Hash{1}, GateMS: 1, CutMS: 1, HoldMS: 1}
	return j.Exclusive(t.Context(), func() error {
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: j.Stream(), Sequence: j.Next(), Operation: p.Set, Creator: w.nodes[roleA].launch, Payload: p})
		if err != nil {
			return err
		}
		_, err = j.Append(t.Context(), raw)
		return err
	})
}

// Leave an entire set pending through another install of the same
// authority. These installs never run catch-up or a retention pass.
func TestReviewSnapshotReserveReinstall(t *testing.T) {
	w, b := newRoleWorldWith(t, 9079, func(_ int, c *RoleConfig) {
		c.Journals = NewSharedJournals(c.Journals.(SegmentJournals).Backend, segment.OriginLimits{Instance: segment.Limits{Segments: 512, Bytes: 8 << 20}, Instances: 64})
		c.reserveSnapshots = true
	})
	w.install()
	js := w.nodes[roleA].r.roles.cfg.Journals.(*SharedJournals)
	j := b.ownJournal(roleA, js)
	b.foreign(roleA, j, 77)
	if err := reviewSnapshotRequest(t, w, j); err != nil {
		t.Fatal(err)
	}
	before := j.Reserve()
	if before.Sets != 1 || before.Owed != 260 || before.Peers != 2 {
		t.Fatalf("before %+v", before)
	}
	w.install()
	if b.ownJournal(roleA, js) != j || j.Reserve() != before {
		t.Fatalf("reinstall changed obligations: %+v -> %+v", before, j.Reserve())
	}
	// A changed peer set rebuilds the closure over the same journal.
	next := w.authority
	next.Admitted = append(slices.Clone(next.Admitted), id(250))
	slices.SortFunc(next.Admitted, func(a, b record.UUID) int { return slices.Compare(a[:], b[:]) })
	if err := w.nodes[roleA].r.Install(next); err != nil {
		t.Fatal(err)
	}
	if r := j.Reserve(); r.Peers != 3 || r.Sets != before.Sets || r.Owed != before.Owed {
		t.Fatalf("after admission %+v", r)
	}
}

func TestReviewSnapshotReserveSmallInstance(t *testing.T) {
	w, b, js := newSharedRoleWorld(t, 9080)
	w.nodes[roleA].r.roles.cfg.reserveSnapshots = true
	w.install()
	j := b.ownJournal(roleA, js[roleA])
	b.foreign(roleA, j, 77)
	before := j.Next()
	if err := reviewSnapshotRequest(t, w, j); !errors.Is(err, segment.ErrNoRoom) || j.Next() != before || j.Reserve().Sets != 0 || j.Err() != nil {
		t.Fatalf("small instance: %v, next %d, reserve %+v", err, j.Next(), j.Reserve())
	}
}
