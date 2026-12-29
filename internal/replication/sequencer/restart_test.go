package sequencer_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// R19 leftover (R05/R08): coverage is recorded only since the Machine
// started, so restart recovery seeds it. After O1 restarts, the successor's
// verified and extended prefix replaces O1's entry with the successor as
// holder, and a later barrier lists it.
func TestSeedCoverageNamesRestartedHolder(t *testing.T) {
	f := newFixture(t)
	h := f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("ab")})
	f.step(sequencer.Granted)
	o1 := f.origin(launchO1)
	o1.complete(true)

	successor := record.Launch{Node: launchO1.Node, Incarnation: uid(40)}
	last := record.NormalRef{Stream: o1.stream, Sequence: o1.durable + 1, Creator: successor, Kind: record.NormalLifetimeReportKind, SHA256: record.Hash{1}}
	seed := record.SourceCoverage{Stream: o1.stream, Holder: successor, Through: last.Sequence, Last: last}
	if err := f.machine.SeedCoverage([]record.SourceCoverage{seed}); err != nil {
		t.Fatal(err)
	}
	f.submitBarrier(launchO2, 2)
	f.step(sequencer.BarrierIssued)
	b := f.net.barriers[len(f.net.barriers)-1].body
	if len(b.Sources) != 1 || b.Sources[0].Holder != successor || b.Sources[0].Last != last || b.Sources[0].Through != last.Sequence {
		t.Fatalf("barrier sources %+v, want the seeded successor coverage", b.Sources)
	}
}

// A seed never shrinks recorded coverage (that would mean asserted durable
// bytes are gone) and must be well formed for an admitted origin stream.
func TestSeedCoverageRefusals(t *testing.T) {
	f := newFixture(t)
	h := f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("ab")})
	f.step(sequencer.Granted)
	o1 := f.origin(launchO1)
	o1.complete(true)
	successor := record.Launch{Node: launchO1.Node, Incarnation: uid(40)}
	at := func(seq uint64) record.SourceCoverage {
		last := record.NormalRef{Stream: o1.stream, Sequence: seq, Creator: successor, Kind: record.NormalLifetimeReportKind}
		return record.SourceCoverage{Stream: o1.stream, Holder: successor, Through: seq, Last: last}
	}
	shorter := at(o1.durable - 1)
	if err := f.machine.SeedCoverage([]record.SourceCoverage{shorter}); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("shrinking seed: %v", err)
	}
	bad := at(o1.durable + 1)
	bad.Through++
	stranger := at(o1.durable + 1)
	stranger.Stream.Origin = uid(90)
	stranger.Last.Stream = stranger.Stream
	for _, s := range []record.SourceCoverage{bad, stranger, {}} {
		if err := f.machine.SeedCoverage([]record.SourceCoverage{s}); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("seed %+v: %v", s, err)
		}
	}
	// A refused batch changes nothing: the good entry before it is not applied.
	if err := f.machine.SeedCoverage([]record.SourceCoverage{at(o1.durable + 1), shorter}); err == nil {
		t.Fatal("mixed batch accepted")
	}
	f.submitBarrier(launchO2, 2)
	f.step(sequencer.BarrierIssued)
	if b := f.net.barriers[len(f.net.barriers)-1].body; len(b.Sources) != 1 || b.Sources[0].Holder != launchO1 {
		t.Fatalf("refused seed changed coverage: %+v", b.Sources)
	}
}

// At an equal prefix a seed must equal the recorded entry: a re-seed of the
// same entry is accepted, a different holder or a different Last is STALE.
func TestSeedCoverageSamePrefixMustMatch(t *testing.T) {
	f := newFixture(t)
	h := f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("ab")})
	f.step(sequencer.Granted)
	o1 := f.origin(launchO1)
	o1.complete(true)
	successor := record.Launch{Node: launchO1.Node, Incarnation: uid(40)}
	seed := func(holder record.Launch, seq uint64, kind uint16) record.SourceCoverage {
		last := record.NormalRef{Stream: o1.stream, Sequence: seq, Creator: holder, Kind: kind}
		return record.SourceCoverage{Stream: o1.stream, Holder: holder, Through: seq, Last: last}
	}
	// The successor at the old holder's own prefix: no report appended.
	if err := f.machine.SeedCoverage([]record.SourceCoverage{seed(successor, o1.durable, record.NormalLifetimeReportKind)}); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("other holder at the recorded prefix: %v", err)
	}
	good := seed(successor, o1.durable+1, record.NormalLifetimeReportKind)
	for i := 0; i < 2; i++ {
		if err := f.machine.SeedCoverage([]record.SourceCoverage{good}); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}
	older := seed(launchO1, o1.durable+1, record.NormalLifetimeReportKind)
	otherLast := seed(successor, o1.durable+1, record.NormalLifetimeSealKind)
	for _, s := range []record.SourceCoverage{older, otherLast} {
		if err := f.machine.SeedCoverage([]record.SourceCoverage{s}); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("seed %+v over %+v: %v", s, good, err)
		}
	}
}

// R19 decision for R08's leftover: a barrier of a revoked origin lifetime
// can never complete (DONE to the old incarnation is refused and its fsync
// already failed BarrierBlocked), so restart ends it without DONE and
// reopens the closure. Barriers of other lifetimes are untouched.
func TestEndRevokedBarriersReopensClosure(t *testing.T) {
	f := newFixture(t)
	h := f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("ab")})
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)

	f.submitBarrier(launchO1, 2)
	f.step(sequencer.BarrierIssued)
	queued := f.submitBarrier(launchO1, 3)
	other := f.submitBarrier(launchO2, 4)
	f.submit(launchO2, 5, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("cd")})
	f.step(sequencer.Waiting)

	if n := f.machine.EndRevokedBarriers(launchO1); n != 2 {
		t.Fatalf("ended %d barriers, want the dispatched and the queued one", n)
	}
	if len(f.net.dones) != 0 {
		t.Fatal("DONE sent to a revoked lifetime")
	}
	if f.machine.CancelBarrier(f.stream(launchO1.Node), queued) {
		t.Fatal("queued barrier of the revoked lifetime still queued")
	}
	if e := f.step(sequencer.BarrierIssued); e.Operation != other {
		t.Fatalf("next event %+v, want O2's barrier", e)
	}
}

// An origin gives up its own barrier only, by its ID, queued or dispatched; the closure
// goes on, and evidence for it that comes later counts for nothing.
func TestEndBarrierIsOfItsOrigin(t *testing.T) {
	f := newFixture(t)
	h := f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("ab")})
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
	cut := f.submitBarrier(launchO1, 2)
	f.step(sequencer.BarrierIssued)
	queued := f.submitBarrier(launchO1, 3)
	other := f.submitBarrier(launchO2, 4)
	if f.machine.EndBarrier(launchO2, cut) || f.machine.EndBarrier(launchO1, other) {
		t.Fatal("ended the barrier of another origin")
	}
	f.step(sequencer.Waiting)
	if !f.machine.EndBarrier(launchO1, queued) || !f.machine.EndBarrier(launchO1, cut) || f.machine.EndBarrier(launchO1, cut) {
		t.Fatal("a barrier ends once")
	}
	if len(f.net.dones) != 0 {
		t.Fatal("DONE for a barrier that was given up")
	}
	if err := f.machine.CompleteBarrier(t.Context(), sequencer.BarrierProof{Operation: cut}); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("late evidence: %v", err)
	}
	if e := f.step(sequencer.BarrierIssued); e.Operation != other {
		t.Fatalf("next event %+v, want O2's barrier", e)
	}
}
