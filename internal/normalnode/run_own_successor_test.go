package normalnode

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// told is what A's origin said of an own write before the power went.
func (w ownWrite) told() (s origin.Status) {
	if w.origin != nil {
		s, _ = w.origin.Status(w.operation)
	}
	return s
}

// effect reports that the origin answered with the write's effect.
func effect(s origin.Status) bool {
	return s.State == origin.Replied && !s.NoEffect && s.Denied == nil
}

// ownCuts makes a world, lets three own writes go one behind the other, and takes the power
// of A, alone or with B, at the at-th sync of A or message between A and B from the first
// write on. It returns the writes, whether each was granted, what A's origin said of each
// before the power went, and whether the power went at all.
func ownCuts(t *testing.T, both, bySync bool, at int, names []string) (w *powerWorld, writes []ownWrite, granted []bool, told []origin.Status, cut bool) {
	t.Helper()
	w = newPowerWorld(t, 133, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	if p := w.power[roleA]; bySync {
		p.mu.Lock()
		p.at = p.syncs + at
		p.mu.Unlock()
	} else {
		w.cutAtMessage(at)
	}
	for _, name := range names {
		write, ok := w.own(name)
		writes, granted = append(writes, write), append(granted, ok)
	}
	cut = w.dark()
	for _, write := range writes {
		told = append(told, write.told())
	}
	w.net.lose.set(nil)
	w.cut(both)
	return w, writes, granted, told, cut
}

// A successor shows the own writes of A that were answered (part 9 of the transactions,
// slice 3b). Three own writes go one behind the other, and the power of A goes, alone or
// with B, at each sync of A and at each message between A and B, so that the cut falls into
// the first, the second or the third and the ones before it were answered. Behind each cut
// the successor begins with the reading of own writes on, and its view is held against what
// A's origin said: an answered write is there, and one that was never granted is not.
func TestASuccessorShowsTheOwnWritesThatWereAnswered(t *testing.T) {
	names := []string{"own0", "own1", "own2"}
	for _, both := range []bool{false, true} {
		for _, bySync := range []bool{true, false} {
			t.Run(fmt.Sprintf("B too %v, at a sync %v", both, bySync), func(t *testing.T) {
				t.Parallel()
				most := 0
				for at := 1; ; at++ {
					w, _, granted, told, cut := ownCuts(t, both, bySync, at, names)
					w.nodes[roleA].r.roles.cfg.runs.ownWrites = true
					if !w.begin() {
						t.Fatalf("cut %d: the successor does not begin", at)
					}
					answered := 0
					for i, name := range names {
						switch shown := w.shows(name); {
						case effect(told[i]) && !shown:
							t.Fatalf("cut %d: %s was answered %+v, and the successor does not show it", at, name, told[i])
						case shown && !granted[i]:
							t.Fatalf("cut %d: the successor shows %s, which was never granted", at, name)
						}
						if effect(told[i]) {
							answered++
						}
					}
					if cut {
						most = max(most, answered)
						continue
					}
					if answered != len(names) || most < 2 {
						t.Fatalf("%d cuts: at the end %d writes were answered, and at most %d behind a cut", at, answered, most)
					}
					t.Logf("%d cuts go through three own writes; up to %d were answered behind a cut", at-1, most)
					return
				}
			})
		}
	}
}
