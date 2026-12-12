package fence

import (
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

var installed = sha256.Sum256([]byte("installed authority"))

func newGate(t testing.TB, log *MemLog) *ServingGate {
	t.Helper()
	g, err := NewServingGate(GateConfig{Closure: id(4), Authority: installed, Launch: launch(10), Log: log})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func equalCounters() Revalidation {
	return Revalidation{G06: true, Volumes: []VolumeCounters{{Volume: id(0x20), InstalledEpoch: 2, FloorEpoch: 2, FloorTerm: 2, Granted: true, GrantEpoch: 2, GrantTerm: 2}}}
}

// Detection gates reads and completions at once and writes the detection
// and the request as separate records with their own ordinals. Quorum
// returning reopens nothing; only revalidation, a written withdrawal and the
// controller's acknowledgement do.
func TestGateDetectionAndReopen(t *testing.T) {
	ctx := t.Context()
	log := &MemLog{}
	g := newGate(t, log)
	if err := g.Admit(Read); err != nil {
		t.Fatal(err)
	}
	if err := g.Detect(ctx, "watch: coordination unavailable"); err != nil {
		t.Fatal(err)
	}
	for _, op := range []Op{Read, Mutation} {
		if err := g.Admit(op); !errors.Is(err, ErrGated) {
			t.Fatalf("admit %v after detection: %v", op, err)
		}
	}
	if err := g.Complete(); !errors.Is(err, ErrGated) {
		t.Fatalf("completion after detection: %v", err)
	}
	rs := log.Records()
	if len(rs) != 2 || rs[0].Kind != Detected || rs[1].Kind != FenceRequested || rs[1].Ref != rs[0].Ordinal || rs[0].Ordinal == rs[1].Ordinal {
		t.Fatalf("records %+v", rs)
	}
	g.QuorumRestored()
	if g.State() != Gated || g.Admit(Read) == nil {
		t.Fatalf("quorum reopened the gate: %v", g.State())
	}
	bad := equalCounters()
	bad.G06 = false
	if err := g.Revalidate(ctx, bad); !errors.Is(err, ErrGated) || g.State() != Gated {
		t.Fatalf("revalidation without G-06: %v %v", err, g.State())
	}
	if err := g.Revalidate(ctx, equalCounters()); err != nil {
		t.Fatal(err)
	}
	if g.State() != Withdrawing || g.Admit(Read) == nil {
		t.Fatalf("withdrawal written but gate %v", g.State())
	}
	requireReopen(t, g, log, rs[1].Ordinal)
}

// requireReopen checks the written withdrawal and that only the controller's
// acknowledgement of exactly that withdrawal reopens the gate.
func requireReopen(t *testing.T, g *ServingGate, log *MemLog, request uint64) {
	t.Helper()
	w := log.Records()[2]
	if w.Kind != Withdrawn || w.Ref != request {
		t.Fatalf("withdrawal %+v", w)
	}
	// A lost acknowledgement keeps the gate closed; a wrong one is refused.
	if err := g.Acknowledged(w.Ordinal + 1); err == nil || g.State() != Withdrawing {
		t.Fatalf("wrong acknowledgement: %v %v", err, g.State())
	}
	if err := g.Acknowledged(w.Ordinal); err != nil || g.State() != Serving || g.Admit(Read) != nil {
		t.Fatalf("acknowledged: %v %v", err, g.State())
	}
	if n := len(log.Records()); n != 3 {
		t.Fatalf("records after reopen %d: detection, request and withdrawal all remain", n)
	}
}

// A grant above the floor means an attempt was allocated meanwhile: the
// closure never reopens under the unchanged authority.
func TestGateSupersededByAllocation(t *testing.T) {
	ctx := t.Context()
	log := &MemLog{}
	g := newGate(t, log)
	if err := g.Detect(ctx, "quorum lost"); err != nil {
		t.Fatal(err)
	}
	r := equalCounters()
	r.G06 = false // A unreachable: the higher grant still closes the authority
	r.Volumes[0].GrantEpoch, r.Volumes[0].GrantTerm = 3, 3
	if err := g.Revalidate(ctx, r); !errors.Is(err, ErrRediscover) || g.State() != Superseded {
		t.Fatalf("higher grant: %v %v", err, g.State())
	}
	if err := g.Revalidate(ctx, equalCounters()); err == nil || g.State() != Superseded {
		t.Fatalf("superseded gate revalidated: %v", err)
	}
	// Unequal counters below the floor or an allocation lost from etcd keep
	// the gate closed.
	for _, v := range []VolumeCounters{
		{Volume: id(0x20), InstalledEpoch: 2, FloorEpoch: 2, FloorTerm: 2, Granted: true, GrantEpoch: 1, GrantTerm: 1},
		{Volume: id(0x20), InstalledEpoch: 2, FloorEpoch: 2, FloorTerm: 2},
		{Volume: id(0x20), InstalledEpoch: 3, FloorEpoch: 2, FloorTerm: 2, Granted: true, GrantEpoch: 2, GrantTerm: 2},
	} {
		h := newGate(t, &MemLog{})
		_ = h.Detect(ctx, "x")
		if err := h.Revalidate(ctx, Revalidation{G06: true, Volumes: []VolumeCounters{v}}); !errors.Is(err, ErrGated) || h.State() != Gated {
			t.Fatalf("%+v: %v %v", v, err, h.State())
		}
	}
	// No allocation ever and an empty floor is the genesis case.
	h := newGate(t, &MemLog{})
	_ = h.Detect(ctx, "x")
	if err := h.Revalidate(ctx, Revalidation{G06: true, Volumes: []VolumeCounters{{Volume: id(0x20), InstalledEpoch: 1}}}); err != nil {
		t.Fatalf("genesis: %v", err)
	}
}

// A record that cannot be written fails closed: the gate stays gated and
// refuses everything.
func TestGateFailsClosedOnLogFailure(t *testing.T) {
	log := &MemLog{Fail: errors.New("disk")}
	g := newGate(t, log)
	if err := g.Detect(t.Context(), "quorum lost"); !errors.Is(err, ErrFailed) {
		t.Fatalf("detect: %v", err)
	}
	if g.Admit(Read) == nil || g.State() != Failed {
		t.Fatalf("gate %v admitted after a failed record", g.State())
	}
}

// The successor gate opens only on a complete close set of its transition
// and a completed install of the same manifest.
func TestSuccessorGateActivation(t *testing.T) {
	ctx := t.Context()
	manifest := sha256.Sum256([]byte("manifest"))
	g, err := NewSuccessorGate(GateConfig{Closure: id(4), Authority: installed, Launch: launch(11), Log: &MemLog{}}, id(9), manifest)
	if err != nil {
		t.Fatal(err)
	}
	if g.Admit(Read) == nil || g.State() != Awaiting {
		t.Fatalf("successor serves before activation: %v", g.State())
	}
	p := promiseOf(predA, 9, 2, 2)
	inv := inventory()
	c, _ := newCloser(t, inv, p)
	if err := g.Activate(c.Status(), Installed{Transition: id(9), Manifest: manifest}); !errors.Is(err, ErrGated) {
		t.Fatalf("activation on an incomplete close set: %v", err)
	}
	for _, d := range inv {
		if d.Launch == launch(10) {
			continue
		}
		if err := c.Reply(ctx, closedReply(t, d.Key, p)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Fence(ctx, Attestation{Ref: sha256.Sum256([]byte("a")), Launch: launch(10), Views: []record.UUID{id(0x40)}}); err != nil {
		t.Fatal(err)
	}
	if err := g.Activate(c.Status(), Installed{Transition: id(9), Manifest: sha256.Sum256([]byte("other"))}); !errors.Is(err, ErrGated) {
		t.Fatalf("activation with another manifest: %v", err)
	}
	if err := g.Activate(c.Status(), Installed{Transition: id(8), Manifest: manifest}); !errors.Is(err, ErrGated) {
		t.Fatalf("activation with another transition: %v", err)
	}
	if err := g.Activate(c.Status(), Installed{Transition: id(9), Manifest: manifest}); err != nil || g.Admit(Read) != nil {
		t.Fatalf("activation: %v %v", err, g.State())
	}
	// Detection on the successor gates it like any other.
	if err := g.Detect(ctx, "x"); err != nil || g.Admit(Mutation) == nil {
		t.Fatalf("successor detection: %v", err)
	}
}
