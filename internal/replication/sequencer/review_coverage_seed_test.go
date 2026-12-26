package sequencer_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// I3 can finish without any origin-held prefixes. Even then an installation
// which another invocation acknowledged must not turn into a fresh Machine.
func TestReviewCoverageCopyOnlyRetry(t *testing.T) {
	f := newFixture(t)
	preds := []record.NormalAuthority{predecessorOf(f.authority, record.Launch{Node: uid(22), Incarnation: uid(23)})}
	origin := originCoverage(f, launchO2, 4)
	held := origin
	held.Holder = launchB
	copies := []record.SourceCoverage{held}
	for range 2 {
		if err := f.machine.SeedReplacedA(preds, copies); err != nil {
			t.Fatalf("copy-only installation or identical retry: %v", err)
		}
	}
	changed := []record.NormalAuthority{predecessorOf(f.authority, record.Launch{Node: uid(22), Incarnation: uid(24)})}
	if err := f.machine.SeedReplacedA(changed, copies); !errors.Is(err, fsapi.Stale) {
		t.Errorf("changed predecessor after copy-only seed: %v", err)
	}
	if err := f.machine.SeedReplacedA(preds, []record.SourceCoverage{origin}); !errors.Is(err, fsapi.Stale) {
		t.Errorf("added origin after copy-only seed: %v", err)
	}
	if len(f.machine.Coverage()) != 0 {
		t.Fatal("retry changed the copy-only seed")
	}
	if err := f.machine.SeedReplacedA(preds, copies); err != nil {
		t.Fatalf("original installation no longer retryable: %v", err)
	}
}

// Reuse the caller's dependency buffer after I3. A lost acknowledgement
// must still permit the original retry and reject the changed one.
func TestReviewCoverageRestartReceipt(t *testing.T) {
	f := newFixture(t)
	preds := []record.NormalAuthority{predecessorOf(f.authority, record.Launch{Node: uid(22), Incarnation: uid(23)})}
	short := originCoverage(f, launchO2, 2)
	long := originCoverage(f, launchO2, 5)
	long.Dependencies = []record.NormalRef{short.Last}
	if err := f.machine.SeedReplacedA(preds, []record.SourceCoverage{long, short}); err != nil {
		t.Fatal(err)
	}
	long.Dependencies[0] = originCoverage(f, launchO2, 3).Last
	if err := f.machine.SeedReplacedA(preds, []record.SourceCoverage{long, short}); !errors.Is(err, fsapi.Stale) {
		t.Errorf("different longest dependency after reuse: %v", err)
	}
	long.Dependencies = []record.NormalRef{short.Last}
	if err := f.machine.SeedReplacedA(preds, []record.SourceCoverage{long, short}); err != nil {
		t.Fatalf("identical retry after reuse: %v", err)
	}
}
