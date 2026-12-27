package normalnode

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

func TestGatedCatchUpInventory(t *testing.T) {
	c := newCatchUpWorld(t, 9035)
	s := c.svc[roleA]
	c.openAll()
	c.write(roleB, 2)
	c.write(roleC, 3)
	c.until("the copies at A", func() bool { return c.through(roleB, roleA) >= 2 && c.through(roleC, roleA) >= 3 })
	n := &Node{repl: s.repl}
	n.catchUp.Store(s)
	a := c.w.authority
	if _, err := n.gatedInventory(t.Context(), a); !errors.Is(err, ErrNotReady) {
		t.Fatalf("no lease: %v", err)
	}
	ctx, release, err := s.repl.lease.take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := n.gatedInventory(t.Context(), a); !errors.Is(err, ErrNotReady) {
		t.Fatalf("borrowed another holder's lease: %v", err)
	}
	out, err := n.gatedInventory(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []int{roleB, roleC} {
		stream := c.own(role).Stream()
		if i := slices.IndexFunc(out, func(v CheckpointStream) bool { return v.Stream == stream }); i < 0 || nextSeqOf(out[i].Source) < 3 {
			t.Fatalf("no durable copy of %v", stream)
		}
	}
	other := a
	other.ManifestVersion++
	if _, err := n.gatedInventory(ctx, other); !errors.Is(err, ErrNotReady) {
		t.Fatalf("another authority: %v", err)
	}
	s.mu.Lock()
	s.wasUnknown = true
	s.mu.Unlock()
	if _, err := n.gatedInventory(ctx, a); !errors.Is(err, errOwnWasUnknown) {
		t.Fatalf("uncertain confirmation history: %v", err)
	}
}

func TestGatedInventoryBinding(t *testing.T) {
	p := newPartnerWorld(t)
	n := &Node{promises: p.promises}
	o := CheckpointOptions{FromCatchUp: true}
	cfg := ReplicationConfig{Checkpoints: &o, SnapshotGate: true, Promises: &PromiseOptions{}}
	bound, err := n.bindGatedInventory(cfg)
	if err != nil || bound.Streams == nil || bound.Promise == nil || o.Streams != nil || o.Promise != nil {
		t.Fatalf("bind: %v", err)
	}
	if _, err := bound.Streams(t.Context(), p.authority); !errors.Is(err, ErrNotReady) {
		t.Fatalf("no catch-up: %v", err)
	}
	if ref, err := bound.Promise(t.Context(), p.authority); err != nil || ref != nil {
		t.Fatalf("unpromised: %v %v", ref, err)
	}
	p.promise(t.Context())
	if _, err := bound.Promise(t.Context(), p.authority); !errors.Is(err, errPromised) {
		t.Fatalf("promise frame unknown: %v", err)
	}
	for _, change := range []func(*CheckpointOptions){
		func(o *CheckpointOptions) { o.Streams = bound.Streams },
		func(o *CheckpointOptions) {
			o.Promise = func(context.Context, record.NormalAuthority) (*record.NormalRef, error) { return nil, nil }
		},
		func(o *CheckpointOptions) { o.Leaser = &CheckpointLeaser{} },
	} {
		mixed := o
		change(&mixed)
		cfg.Checkpoints = &mixed
		if _, err := n.bindGatedInventory(cfg); err == nil {
			t.Fatal("mixed evidence or trim admitted")
		}
	}
}

// The producer over the catch-up's copies looks for earlier data as the client path does:
// it takes the journals' root, refuses other journals, and A waits for every node's word.
func TestGatedProducerLooksForEarlierData(t *testing.T) {
	c, _, ofC := written(t, 9833)
	n := c.hosts[roleC]
	look := func(js Journals) error {
		n.earlier, n.journal, n.repl.earlier = earlierFinding{}, nil, nil
		return n.takeJournal(ReplicationConfig{Checkpoints: &CheckpointOptions{FromCatchUp: true}, Roles: &RoleConfig{Journals: js}})
	}
	if err := look(NewSharedJournals(diskWith(t, ofC), segment.OriginLimits{})); err != nil {
		t.Fatal(err)
	}
	if err := n.repl.Install(another(c.authority)); !errors.Is(err, ErrEarlierData) {
		t.Fatalf("over data: %v", err)
	}
	if err := look(SegmentJournals{Backend: diskWith(t, ofC)}); err == nil || n.repl.earlier != nil {
		t.Fatalf("took journals that it cannot share: %v", err)
	}
	if err := n.takeJournal(ReplicationConfig{Checkpoints: &CheckpointOptions{}}); err != nil || n.repl.earlier != nil {
		t.Fatalf("a producer with other evidence looks: %v", err)
	}

	a := newPartnerWorld(t).nodes[roleA].r
	if absent, silent := a.unconfirmed(); len(absent)+len(silent) != 0 {
		t.Fatalf("waits without the look: %v %v", absent, silent)
	}
	a.earlier = func(context.Context, record.NormalAuthority) error { return nil }
	if absent, silent := a.unconfirmed(); len(absent)+len(silent) != roles {
		t.Fatalf("does not wait for every node: %v %v", absent, silent)
	}
}
