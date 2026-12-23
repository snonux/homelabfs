package storagecrash

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/storage"
)

// blockedPoints are the journal writer's steps a seed of
// TestStopSeedsBlocked fails: each write, sync and step of a rotation, and
// (task gc5) a write that stops at a random byte with ENOSPC (cutWrite; twice,
// so that one seed in six takes it).
const cutWrite = "cut-write"

var blockedPoints = []string{
	cutWrite, cutWrite,
	"before-append", "after-append", "before-sync", "after-sync",
	"before-create", "after-create", "before-rename", "after-rename",
	"before-directory-sync", "after-directory-sync",
}

// Seeds of TestStopSeedsBlocked, and the share of them that must block on a
// floored record: one in blockedShare.
const (
	blockedSeeds = 60
	blockedShare = 2
)

// blockedStop is what one seed reached.
type blockedStop struct {
	floored bool   // the service blocked and the kept record names a floor
	applied bool   // the failed command was there after the start
	cut     bool   // a write was cut
	cutKind uint16 // the frame kind of that write
}

// TestStopSeedsBlocked (task 0c5) is the one family without a kill: a
// journal step fails at a random command of the wide script, the service
// blocks, and the process stops normally. The stop must keep the S6b guard
// and the next start must serve every acknowledged command, with the failed
// one whole or absent; the volume then works on, and its next clean stop
// drops the guard. Before the fix such a stop dropped the guard with a
// suffix left, and U1 refused every later start.
// HFS_CRASH_SEEDS sets the number of seeds; 0 under -short.
func TestStopSeedsBlocked(t *testing.T) {
	seeds := blockedSeeds
	if testing.Short() {
		seeds = 0
	}
	if v := os.Getenv("HFS_CRASH_SEEDS"); v != "" {
		var err error
		if seeds, err = strconv.Atoi(v); err != nil {
			t.Fatalf("HFS_CRASH_SEEDS=%q: %v", v, err)
		}
	}
	if seeds == 0 {
		t.Skip("no seeds")
	}
	results := make([]blockedStop, seeds)
	t.Run("seeds", func(t *testing.T) {
		for i := range seeds {
			seed := uint64(500 + i)
			t.Run(fmt.Sprintf("%s/seed-%d", blockedPoints[seed%uint64(len(blockedPoints))], seed), func(t *testing.T) {
				t.Parallel()
				r, err := stopBlocked(t, seed, false)
				if err != nil {
					t.Fatal(err)
				}
				results[i] = r
			})
		}
	})
	floored, applied := 0, 0
	for _, r := range results {
		if r.floored {
			floored++
		}
		if r.applied {
			applied++
		}
	}
	t.Logf("%d of %d seeds blocked on a floored record; the failed command was applied in %d", floored, seeds, applied)
	if floored < seeds/blockedShare {
		t.Errorf("only %d of %d seeds blocked on a floored record, want at least %d", floored, seeds, seeds/blockedShare)
	}
}

// TestStopSeedsCutFrame (task rc5) holds both sides of the rule for a cut
// write with fixed seeds of TestStopSeedsBlocked. A create journals and syncs
// its COMMIT, applies it, and then journals its handle's pin; an unlink does
// the same with the reclaim. If that later frame is cut, the client gets an
// error although the command is durable, and the undo must leave it alone.
// If the cut frame is the command's own COMMIT, even one written whole, the
// undo must take it back and the command must be absent.
func TestStopSeedsCutFrame(t *testing.T) {
	for _, c := range []struct {
		name    string
		seed    uint64
		whole   bool // the cut write reaches the disk whole, and still fails
		applied bool
	}{
		{"create-pin", 660, false, true},
		{"unlink-reclaim", 661, false, true},
		{"own-commit-whole", 684, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r, err := stopBlocked(t, c.seed, c.whole)
			if err != nil {
				t.Fatal(err)
			}
			if !r.cut || r.applied != c.applied || c.whole && r.cutKind != cutKinds["commit"] {
				t.Fatalf("fixture: %+v, want a cut write and applied %v", r, c.applied)
			}
		})
	}
}

// TestLowerIntervalAfterCrashRefuses is the operator rule in
// docs/spec/Durability/03-reuse-trim-performance.md: the redo bound (R5)
// follows the interval size of the start, not of the run that crashed. A
// start with a much smaller IntervalBytes refuses the kept store and changes
// no file; the old value opens it.
func TestLowerIntervalAfterCrashRefuses(t *testing.T) {
	v := killedTrim(t, midRun)
	v.Interval = 1 // ten bytes of suffix
	startRefused(t, v, "exceeds the redo bound")
	v.Interval = 0 // what the killed run used
	startOpens(t, v).close()
}

// stopBlocked runs one seed. With whole, a cut write puts the whole frame on
// the disk before it fails.
func stopBlocked(t *testing.T, seed uint64, whole bool) (r blockedStop, err error) {
	rng := rand.New(rand.NewPCG(seed, 0x0c5))
	v := format(t, t.TempDir())
	v.Reuse, v.Trim = true, true
	v.Interval = intervalBytes << rng.IntN(4)
	point, from, nth := blockedPoints[seed%uint64(len(blockedPoints))], 70+rng.IntN(60), 1+rng.IntN(3)

	n := attach(t, v, nil)
	defer n.close()
	armed := false
	n.c.Segment.Failpoint = func(p string) error {
		if armed && p == point {
			if nth--; nth == 0 {
				return errors.New("injected journal fault")
			}
		}
		return nil
	}
	committed := false // the running command's own COMMIT was written whole
	n.c.Source = &cutSource{Filesystem: n.c.Source, pick: func(kind uint16, size int) (int, bool) {
		if !armed || point != cutWrite {
			return 0, false
		}
		nth--
		keep := rng.IntN(size + 1)
		if nth == 0 {
			r.cut, r.cutKind = true, kind
		} else if kind == cutKinds["commit"] {
			committed = true
		}
		if whole {
			keep = size
		}
		return keep, nth == 0
	}}
	if err = n.start(0); err != nil {
		return r, err
	}
	ops, creates := wideScript(seed, 200), 0
	before, inFlight := map[string][]byte{}, -1
	for i, o := range ops {
		armed = i >= from
		sent, acked := false, false
		committed = false
		runErr := n.run(o, func(s string) { sent, acked = sent || s == "S", acked || s == "A" }, func() {})
		if acked {
			o.applyTo(before)
		} else if sent {
			inFlight = i
		}
		if acked && o.Kind == "create" {
			creates++
		}
		if n.service.State() == fsservice.Blocked {
			break
		}
		if runErr != nil {
			return r, fmt.Errorf("op %d (%v): %w", i, o, runErr)
		}
	}
	if n.service.State() != fsservice.Blocked {
		return r, nil // the script had no such step left
	}
	err = n.stop()
	n.close()
	if err != nil {
		return r, fmt.Errorf("stop: %w", err)
	}
	g, err := readGuard(indexPath(v, 0))
	if err != nil {
		return r, err
	}
	if r.floored = storage.MarkSequence(g.record.Floor) != 0; r.floored {
		if err = guardOn(indexPath(v, 0)); err != nil {
			return r, fmt.Errorf("after the blocked stop: %w", err)
		}
	}

	m := attach(t, v, nil)
	defer m.close()
	if err = m.start(0); err != nil {
		return r, fmt.Errorf("start after the blocked stop: %w", err)
	}
	if st := m.service.Reuse(); !st.Reused {
		return r, fmt.Errorf("the store was not reused: %+v", st)
	}
	got, outcome, err := judge(crashCase{}, m, ops, inFlight, before)
	if err != nil {
		return r, err
	}
	if r.applied = outcome == outApplied; r.applied && ops[inFlight].Kind == "create" {
		creates++
	}
	// The undo takes back the cut frame and nothing before it
	// (docs/spec/Journal-format/02-record-kinds-and-segments.md, task gc5), and
	// an error never promised a rollback (docs/spec/Filesystem-service.md). So
	// the failed command is there exactly if its own COMMIT was complete before
	// the cut write, which was then a later frame of it (task rc5).
	if r.cut && inFlight >= 0 && r.applied != committed {
		if r.applied {
			return r, fmt.Errorf("op %d (%v) is there: its cut frame (kind %d) was not undone", inFlight, ops[inFlight], r.cutKind)
		}
		return r, fmt.Errorf("op %d (%v) is lost: its COMMIT was complete before the cut frame (kind %d)", inFlight, ops[inFlight], r.cutKind)
	}
	if err = checkReclaims(m, got, creates, false); err != nil {
		return r, err
	}
	if err = afterReopen(t, v, m, got, creates, false, false, ""); err != nil {
		return r, err
	}
	return r, guardOff(indexPath(v, 0))
}
