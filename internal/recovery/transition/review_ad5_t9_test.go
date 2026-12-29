package transition

// Attacks of the independent review of T9a and T9b (docs/reviews/REVIEW-ad5-t3.md, "T9a and T9b").
// A test with Shows in its name passes while the finding is there; the cure turns it round.

import (
	"context"
	"errors"
	"io"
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
	at string // "open": inside the write, "lock": between the read of the log and the write
	do func()
}

func (m *meanwhile) LockDir(ctx context.Context, name string) (io.Closer, error) {
	if do := m.do; do != nil && m.at == "lock" && strings.Contains(name, "/volumes/") {
		m.do = nil
		do()
	}
	return m.Simulator.LockDir(ctx, name)
}

func (m *meanwhile) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if do := m.do; do != nil && m.at == "open" && flag&os.O_CREATE != 0 && strings.Contains(name, "/volumes/") {
		m.do = nil
		do()
	}
	return m.Simulator.Open(ctx, name, flag, perm)
}

// Finding 15, cured. Two Stores over one control root, as of a takeover and of a placement in one daemon. Wherever the other one
// comes, one of them has the volume and the other is refused, and no record that was synced is replaced.
func TestReviewT9ASecondStoreReplacesNoRecord(t *testing.T) {
	for _, before := range []string{"open", "lock"} {
		sim, err := vfs.NewSimulator(vfs.Config{Seed: 1, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
		if err != nil {
			t.Fatal(err)
		}
		disk := &meanwhile{Simulator: sim, at: before}
		one, err1 := NewStore(disk, testCluster)
		two, err2 := NewStore(sim, testCluster)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		other := fill[record.UUID](0x21)
		h := testHeader(TriggerSequencer)
		h.Members = h.Members[:1] // that of a second volume would see it
		var errTwo error
		disk.do = func() { _, errTwo = two.Create(t.Context(), other, launch2, h) }
		_, errOne := one.Create(t.Context(), testAttempt, launch1, h)
		want, refused, why := testAttempt, errTwo, vfs.ErrLocked
		if before == "lock" { // the first one read the log before, and writes after
			want, refused, why = other, errOne, fs.ErrExist
		}
		if (errOne == nil) == (errTwo == nil) || !errors.Is(refused, why) {
			t.Fatalf("%s: %v, %v", before, errOne, errTwo)
		}
		sim.Crash()
		if by, ok, err := openStore(t, sim).Owner(t.Context(), h.Members[0]); err != nil || !ok || by != want {
			t.Fatalf("%s: %v %v %v", before, by, ok, err)
		}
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
