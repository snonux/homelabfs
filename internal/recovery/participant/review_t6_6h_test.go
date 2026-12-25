package participant

import (
	"crypto/sha256"
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of T6 slice 6h (b35b9118). A test with "Shows" in its name passes while its finding is open.

// C43, over random floors of two predecessors. Whenever a node says that the registry is in the way,
// the next attempt, with the revision that it names and with higher counters, is taken by both. Else
// all guests would stop for nothing.
func TestReviewT66hTheRegistryIsBlamedOnlyIfItIsToBlame(t *testing.T) {
	self, x, y := launch(nodeC, life1), authority(0x20), authority(0x30)
	blamed, other := 0, map[string]int{}
	for seed := range uint64(400) {
		rng := rand.New(rand.NewPCG(seed, 66))
		d, _ := startOver(t, newDisk(t, seed, vfs.Lose), self, &etcd{}, x, y)
		counters := []uint64{2, 3, 4, 7, math.MaxUint64}
		for i, a := range []record.NormalAuthority{x, y} {
			for range rng.IntN(3) {
				r := both(t, StepPromise, self, byte(20+i*10+rng.IntN(8)), 1+rng.Uint64N(12), counters[rng.IntN(5)], a)
				_, _ = d.node.Handle(t.Context(), r) // may be refused
			}
		}
		own := 1 + rng.Uint64N(14)
		d.node.revision = func() uint64 { return own }
		r := both(t, StepPromise, self, 60, 1+rng.Uint64N(14), counters[rng.IntN(4)], x, y)
		_, err := d.node.Handle(t.Context(), r)
		var kept *Refusal
		var ahead *RevisionAhead
		need := uint64(0)
		switch {
		case errors.As(err, &ahead):
			need = ahead.Promise
		case errors.As(err, &kept) && kept.Reason == ReasonRevision:
			need = kept.Kept
		case err != nil:
			body, _ := Refused{Err: &shownError{error: err}}.Reply(askOf(r))
			other[body.Name()]++
			continue
		default:
			continue
		}
		blamed++
		own = 1000
		next := both(t, StepPromise, self, 61, need, 100, x, y)
		_, err = d.node.Handle(t.Context(), next)
		if errors.As(err, &kept) && kept.Reason == ReasonRevision && ahead != nil {
			// The node keeps a higher one still, and says so now. That is not the end of the way.
			_, err = d.node.Handle(t.Context(), both(t, StepPromise, self, 62, kept.Kept, 101, x, y))
		}
		if err != nil {
			t.Fatalf("seed %d: told to raise to %d, and then: %v", seed, need, err)
		}
	}
	t.Logf("%d times the registry was to blame; else %v", blamed, other)
	if blamed < 20 || other["NEVER(counters-exhausted)"] == 0 {
		t.Fatal("too few cases")
	}
}

func lossOf(t *testing.T, pred record.NormalAuthority) []byte {
	t.Helper()
	vol, next := pred.Volumes[0].Volume, id(0x77)
	sum := func(s string) record.Hash { return sha256.Sum256([]byte(s)) }
	old := record.OriginStream{Cluster: cluster, Volume: vol, Generation: id(3), Configuration: id(0x30), Epoch: 6, Origin: id(0x44), Journal: id(0x46)}
	a := record.Launch{Node: id(0x44), Incarnation: id(0x45)}
	cert := record.NormalRef{Stream: old, Sequence: 5, Creator: a, Kind: record.NormalSelectionKind, SHA256: sum("certificate")}
	p := record.NormalLossRecovery{Transition: id(0xe1), Closure: id(4), NewGeneration: next, Predecessors: []record.Hash{hashOf(t, pred)},
		Baselines: []record.Hash{}, Excluded: []record.LossSuffix{}, Uncertain: []record.NormalRef{}, UnknownOutcomes: 1,
		Namespace:  record.NormalNamespace{Registry: id(2), Generation: next, Serial: 1},
		Preserved:  []record.PreservedCopy{{Holder: a, Stream: old, Through: 5, Last: &cert, Manifest: sum("manifest")}},
		Exclusions: []record.Hash{sum("exclusion")}, Evidence: sum("evidence"), Plan: sum("plan"), Approval: sum("approval"), Reservation: sum("reservation")}
	p.Cuts = []record.NormalCut{{Volume: vol, Selected: record.SelectedRef{Slot: record.OrderedSlot{Authority: p.Predecessors[0], Sequencer: a, Serial: 2}, Certificate: cert}}}
	stream := record.OriginStream{Cluster: cluster, Volume: vol, Generation: next, Configuration: id(0x30), Epoch: 8, Origin: id(0x44), Journal: id(0x47)}
	b, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 2, Operation: id(0xe2), Creator: record.Launch{Node: id(0x44), Incarnation: id(0x56)}, Payload: p})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Finding 61. Part 15 says that a predecessor that was retired is told before the registry revision
// (C43). It is not: Floor knows no retirement. Which one is told hangs on the order of the hashes, and
// a promise above the node's own registry hides it always.
func TestReviewT66hShowsARetiredPredecessorBehindTheRegistry(t *testing.T) {
	self, x, y := launch(nodeC, life1), authority(0x20), authority(0x30)
	if h, g := hashOf(t, x), hashOf(t, y); strings.Compare(string(h[:]), string(g[:])) > 0 {
		x, y = y, x // x is asked first
	}
	d, _ := startOver(t, newDisk(t, 1, vfs.Lose), self, &etcd{}, x, y)
	handle(t, d, both(t, StepPromise, self, 7, 9, 2, x))
	if err := d.promises.Retire(t.Context(), y, lossOf(t, y)); err != nil {
		t.Fatal(err)
	}
	r := both(t, StepPromise, self, 9, 4, 3, x, y)
	_, err := d.node.Handle(t.Context(), r)
	if got := refusedAs(t, r, err, "NEVER(registry-revision)"); got.Kept != 9 {
		t.Fatalf("%+v", got)
	}
	d.node.revision = func() uint64 { return 5 }
	r = both(t, StepPromise, self, 10, 9, 4, x, y)
	_, err = d.node.Handle(t.Context(), r)
	refusedAs(t, r, err, "PERSON(revision-ahead)")
	d.node.revision = func() uint64 { return 9 } // raised, as it was told
	_, err = d.node.Handle(t.Context(), r)
	refusedAs(t, r, err, "NEVER(retired)")
}

// Finding 62, cured with C64 and turned round: what the status asks of the store waits for no sync.
func TestReviewT66hTracesWaitForNoDisk(t *testing.T) {
	root, self, a := newDisk(t, 1, vfs.Lose), launch(nodeA, life1), authority(0x20)
	d, _ := startOver(t, root, self, &etcd{}, a)
	hangs, let := make(chan struct{}), make(chan struct{})
	first := true
	root.set(func(_ int, op, _ string) error {
		if first && strings.Contains(strings.ToLower(op), "sync") {
			first = false
			close(hangs)
			<-let
		}
		return nil
	})
	done := make(chan error, 1)
	go func() { _, err := d.node.Handle(t.Context(), bare(t, StepGate, self, a, 9)); done <- err }()
	<-hangs
	told := make(chan []Trace, 1)
	go func() { told <- d.node.store.Traces() }()
	select {
	case got := <-told:
		if len(got) != 1 || len(got[0].Steps) != 0 || !slices.Equal(got[0].Unanswered, []record.Hash{hashOf(t, a)}) {
			t.Errorf("%+v", got)
		}
	case <-time.After(20 * time.Second):
		t.Error("the traces wait for the disk")
	}
	close(let)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
