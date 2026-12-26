package sequencer_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func TestSeedCoverageBatchConflicts(t *testing.T) {
	f := newFixture(t)
	a := originCoverage(f, launchO1, 7)
	b := originCoverage(f, launchO2, 4)
	different := b
	different.Last.SHA256[0]++
	for _, conflict := range []record.SourceCoverage{different, originCoverage(f, launchO2, 2)} {
		for _, batch := range [][]record.SourceCoverage{{a, b, conflict}, {conflict, b, a}} {
			if err := f.machine.SeedCoverage(batch); !errors.Is(err, fsapi.Stale) {
				t.Fatalf("conflicting coverage returned %v", err)
			}
			if len(f.machine.Coverage()) != 0 {
				t.Fatal("applied part of a refused batch")
			}
		}
	}
	if err := f.machine.SeedCoverage([]record.SourceCoverage{a, b, a}); err != nil {
		t.Fatal(err)
	}
	if got := f.machine.Coverage(); len(got) != 2 {
		t.Fatalf("got %d streams", len(got))
	}
}

func TestSeedCoveragePrivateDependencies(t *testing.T) {
	f := newFixture(t)
	dep := originCoverage(f, launchO1, 1).Last
	b := originCoverage(f, launchO2, 4)
	b.Dependencies = []record.NormalRef{dep}
	if err := f.machine.SeedCoverage([]record.SourceCoverage{b}); err != nil {
		t.Fatal(err)
	}
	b.Dependencies[0].SHA256[0]++
	if f.machine.Coverage()[0].Dependencies[0] != dep {
		t.Error("input changed installed evidence")
	}
	if err := f.machine.SeedCoverage([]record.SourceCoverage{b}); !errors.Is(err, fsapi.Stale) {
		t.Errorf("same prefix with changed evidence: %v", err)
	}
	f.machine.Coverage()[0].Dependencies[0].SHA256[0]++
	if f.machine.Coverage()[0].Dependencies[0] != dep {
		t.Error("returned coverage changed installed evidence")
	}
}

func TestSeedReplacedAConflictBelowMaximum(t *testing.T) {
	f := newFixture(t)
	p := predecessorOf(f.authority, record.Launch{Node: uid(22), Incarnation: uid(23)})
	short := originCoverage(f, launchO1, 2)
	other := short
	other.Last.SHA256[0]++
	long := originCoverage(f, launchO1, 4)
	for _, src := range [][]record.SourceCoverage{{long, short, other}, {short, long, other}, {other, short, long}} {
		if err := f.machine.SeedReplacedA([]record.NormalAuthority{p}, src); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("contradiction below the longest prefix: %v", err)
		}
		if len(f.machine.Coverage()) != 0 {
			t.Fatal("recorded a prefix after a contradiction")
		}
	}
}

func TestEmptyRecoveryAndTransferAreExclusive(t *testing.T) {
	h := newHandoff(t, "granted")
	x := h.export(t)
	x.Holders = nil
	in := h.input(t, x)
	for _, firstRecovery := range []bool{false, true} {
		ap, frames := h.successor(t)
		h.fetch(t, frames, x, nil)
		recoverA := func() error { return ap.SeedReplacedA([]record.NormalAuthority{in.Predecessor}, nil) }
		transfer := func() error { return ap.ImportTransfer(in) }
		first, other := transfer, recoverA
		if firstRecovery {
			first, other = recoverA, transfer
		}
		if err := first(); err != nil {
			t.Fatal(err)
		}
		if err := other(); !errors.Is(err, fsapi.Stale) {
			t.Errorf("recovery first %v: mixed two histories on a fresh machine: %v", firstRecovery, err)
		}
		if err := first(); err != nil {
			t.Fatalf("legitimate retry: %v", err)
		}
	}
}
