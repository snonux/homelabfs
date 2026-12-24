package storagecrash

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
)

// Review of rc5, round 3: the cure of N7. The redo commit of one start takes a floor.

// TestRC5Review3KilledAroundFloorCommit kills that start before, in and after its
// commit, with both keys, with a redo and with nothing to redo. Each copy must start
// with both keys, serve everything, and have the floor or not have it, never another.
func TestRC5Review3KilledAroundFloorCommit(t *testing.T) {
	for name, make := range map[string]func(*testing.T) (volume, map[string][]byte){
		"redo":            func(t *testing.T) (volume, map[string][]byte) { return lostCommit(t, true) },
		"nothing to redo": nothingToRedo,
	} {
		t.Run(name, func(t *testing.T) {
			lost, want := make(t)
			_, _, next := keptMarks(t, lost)
			for _, at := range []failpoint.Name{failpoint.RecoverThroughChecked, failpoint.RecoverSuffixMeasured, failpoint.RecoverRedoWrite,
				failpoint.StorageCut, failpoint.StorageCommitFlushed, failpoint.StorageCommitFloorChosen, failpoint.StorageCommitPages,
				failpoint.StorageCommitMeta, failpoint.StorageCommitReread, failpoint.RecoverRedoCommitted, failpoint.RecoverServing} {
				for _, on := range []bool{false, true} {
					v := copyVolume(t, lost)
					v.Trim = on
					reg, ctl := failpoint.NewForTesting()
					held, err := ctl.Enable(at, failpoint.Rule{Action: failpoint.Block})
					if err != nil {
						t.Fatal(err)
					}
					n := attach(t, v, reg)
					n.v.Reuse = true
					done := newDone(func() error { return n.start(0) })
					select {
					case <-held.Triggered():
					case err := <-done:
						n.close()
						if err != nil || at != failpoint.RecoverRedoWrite || name == "redo" {
							t.Errorf("%s, trim=%v: not reached: %v", at, on, err)
						}
						continue
					case <-time.After(30 * time.Second):
						t.Fatalf("%s: hangs", at)
					}
					killed := copyVolume(t, v)
					held.Release()
					if err := <-done; err != nil {
						t.Errorf("%s, trim=%v: the start itself: %v", at, on, err)
					}
					n.close()
					_, floor, _ := keptMarks(t, killed)
					if floor != 0 && floor != next {
						t.Errorf("%s, trim=%v: floor %d, want 0 or %d", at, on, floor, next)
					}
					t.Logf("%s, trim=%v: killed with floor %d", at, on, floor)
					for _, key := range []bool{false, true} {
						again := copyVolume(t, killed)
						startsAndServes(t, again, key, want, fmt.Sprintf("%s, trim=%v, then", at, on))
						if _, floor, _ := keptMarks(t, again); floor < next {
							t.Errorf("%s, trim=%v then %v: floor %d after it served", at, on, key, floor)
						}
						startsAndServes(t, again, !key, want, "and once more")
					}
				}
			}
		})
	}
}

func newDone(f func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	return done
}

// TestRC5Review3FailedStartThenAnother: a start fails in its redo, or behind its
// commit. The next one in the same process serves, and the record of the failed one
// has no floor if nothing was committed.
func TestRC5Review3FailedStartThenAnother(t *testing.T) {
	lost, want := lostCommit(t, true)
	_, _, next := keptMarks(t, lost)
	for at, committed := range map[failpoint.Name]bool{failpoint.ApplyBeforeApply: false, failpoint.ApplyAfterApply: false, failpoint.RecoverServing: true} {
		for _, on := range []bool{false, true} {
			v := copyVolume(t, lost)
			v.Trim = on
			reg, ctl := failpoint.NewForTesting()
			if _, err := ctl.Enable(at, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("test: stop")}); err != nil {
				t.Fatal(err)
			}
			n := attach(t, v, reg)
			n.v.Reuse = true
			err := n.start(0)
			n.close()
			if err == nil || !strings.Contains(err.Error(), "test: stop") {
				t.Fatalf("%s: %v", at, err)
			}
			if _, floor, _ := keptMarks(t, v); committed != (floor == next) || !committed && floor != 0 {
				t.Errorf("%s, trim=%v: the failed start left floor %d", at, on, floor)
			}
			startsAndServes(t, v, on, want, string(at))
			startsAndServes(t, v, !on, want, string(at))
		}
	}
}

// TestRC5Review3LostAgain: the storage loses the floor's own commit as well, after the
// volume went on. With the key off nothing was trimmed, so the old record still fits.
// With the key on it fits until the next trim, and then the start must refuse.
func TestRC5Review3LostAgain(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprint(on), func(t *testing.T) {
			lost, want := lostCommit(t, true)
			v := copyVolume(t, lost)
			v.Trim = on
			for _, m := range grow(t, "z", v, 8, 60, want) {
				put(t, m.v, lost, "ws-1/data")
				first := firstOf(t, journalFiles(t, m.v)[0])
				_, _, next := keptMarks(t, m.v)
				n, err := reopenReuse(t, m.v, false)
				if err != nil {
					if first == next+1 && !strings.Contains(err.Error(), "redo source sequence") {
						t.Logf("%s refused, journal from %d: %v", m.name, first, err)
					}
					continue
				}
				got, err := n.snapshot()
				n.close()
				if first != next+1 {
					t.Fatalf("%s: serves a journal from %d over next_floor %d", m.name, first, next)
				}
				if err == nil && diff(got, m.want) != "" {
					t.Fatalf("%s: wrong: %s", m.name, diff(got, m.want))
				}
			}
		})
	}
}
