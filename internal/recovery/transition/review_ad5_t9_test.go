package transition

// Attacks of the independent review of T9a and T9b (docs/reviews/REVIEW-ad5-t3.md, "T9a and T9b").
// A test with Shows in its name passes while the finding is there; the cure turns it round.

import (
	"context"
	"io/fs"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// meanwhile runs do once, right before the first record of a volume's log is begun.
type meanwhile struct {
	*vfs.Simulator
	do func()
}

func (m *meanwhile) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if do := m.do; do != nil && flag&os.O_CREATE != 0 && strings.Contains(name, "/volumes/") {
		m.do = nil
		do()
	}
	return m.Simulator.Open(ctx, name, flag, perm)
}

// Finding 6. Two Stores over one control root, as of a takeover and of a placement in one daemon. The record that one made
// durable is replaced by the other, and both have the volume. Before 853e03e2 the exclusive create refused the second.
func TestReviewT9ShowsASecondStoreReplacesARecord(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{Seed: 1, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	disk := &meanwhile{Simulator: sim}
	one, err1 := NewStore(disk, testCluster)
	two, err2 := NewStore(sim, testCluster)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	other := fill[record.UUID](0x21)
	h := testHeader(TriggerSequencer)
	h.Members = h.Members[:1] // that of a second volume would see it
	disk.do = func() {
		if _, err := two.Create(t.Context(), other, launch2, h); err != nil {
			t.Fatal("the other store:", err)
		}
		if by, ok, err := two.Owner(t.Context(), h.Members[0]); err != nil || !ok || by != other {
			t.Fatal(by, ok, err)
		}
	}
	if _, err := one.Create(t.Context(), testAttempt, launch1, h); err != nil {
		t.Fatalf("the finding is gone: %v", err)
	}
	if by, ok, err := two.Owner(t.Context(), h.Members[0]); err != nil || !ok || by != testAttempt {
		t.Fatalf("the record was not replaced: %v %v %v", by, ok, err)
	}
}

// What a write that did not end left under the temporary name is never in the way, whatever is in it, and it is no record.
func TestReviewT9ALeftTemporaryFileIsNoRecord(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{Seed: 1, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(sim, testCluster)
	if err != nil {
		t.Fatal(err)
	}
	l, err := s.Create(t.Context(), testAttempt, launch1, testHeader(TriggerSequencer))
	if err != nil {
		t.Fatal(err)
	}
	for n := uint64(1); n <= 4; n++ { // also beside a record that is there, and behind a hole
		f, err := sim.Open(t.Context(), l.dir+"/"+recordName(n)+tempSuffix, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(t.Context(), make([]byte, MaxRecordBytes+1), 0); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if l, err = s.Load(t.Context(), testAttempt, launch2); err != nil || len(l.Records()) != 1 {
		t.Fatal(err)
	}
	if err := l.commit(t.Context(), Record{Type: TypeIntent, Step: 17}); err != nil {
		t.Fatal(err)
	}
	if l, err = s.Load(t.Context(), testAttempt, launch2); err != nil || len(l.Records()) != 2 {
		t.Fatal(err)
	}
}
