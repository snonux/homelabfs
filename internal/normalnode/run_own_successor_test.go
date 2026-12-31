package normalnode

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/origintxn"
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
					w, writes, granted, told, cut := ownCuts(t, both, bySync, at, names)
					read, _ := w.readOwnWrites()
					for _, n := range w.nodes { // every node recovers the history before it takes its role
						n.r.roles.cfg.runs.ownWrites = true
					}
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
						case shown != slices.ContainsFunc(read, func(x origintxn.OwnWrite) bool { return x.Commit && x.Operation == writes[i].operation }):
							t.Fatalf("cut %d: the successor shows %s: %v, and the recovery read %+v", at, name, shown, read)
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

// A retried own write is not done a second time by the successor (part 9 of the
// transactions, slice 3b). The writes were answered, the power of A and B went, and the
// successor began. Its view's ledger knows the operation of each as done, from the receipt
// of its slot in the recovered image, so the same request under the same operation is
// refused as a repeat, as the ledger does for every write: no second grant, and the entries
// are there once. A new write behind it is granted.
//
// With a permanent ledger, as every daemon has it, the recovered image has no receipts, and the
// recovery itself says the operations (fsservice.TransactionRecovery.WithoutReceipts).
func TestARetriedOwnWriteIsNotDoneASecondTimeByTheSuccessor(t *testing.T) {
	for _, ledger := range []int{0, 64} {
		t.Run(fmt.Sprintf("ledger %d", ledger), func(t *testing.T) { retriedOwnWrite(t, ledger) })
	}
}

func retriedOwnWrite(t *testing.T, ledger int) {
	w, writes, _, told, _ := ownCuts(t, true, true, 1<<30, []string{"own0", "own1"})
	for _, n := range w.nodes {
		n.r.roles.cfg.runs.ownWrites, n.r.roles.cfg.Limits.Ledger = true, ledger
	}
	if !effect(told[0]) || !effect(told[1]) || !w.begin() {
		t.Fatalf("the writes were answered %+v, or the successor does not begin", told)
	}
	cl, before := w.closure(), len(w.a.grants)
	if n := len(w.nodes[roleA].r.roles.begins.history.Images()[0].Image.Receipts); (n == 0) != (ledger > 0) {
		t.Fatalf("the recovered image has %d receipts", n)
	}
	for i, x := range writes {
		if err := cl.view.PlanIdentity(t.Context(), x.operation, fsapi.ObjectID{}); err == nil {
			t.Fatalf("the ledger of the successor's view does not know the operation of own%d", i)
		}
	}
	again := writes[0].request
	again.Launch = w.nodes[roleA].launch
	err := cl.sequence(t.Context(), func(ctx context.Context) error {
		if err := cl.machine.Submit(again); err != nil {
			return err
		}
		_, err := cl.pump(ctx, again.Wire.Operation)
		return err
	})
	if err != nil || len(w.a.grants) != before {
		t.Fatalf("the retried write: %v, and %d new grants", err, len(w.a.grants)-before)
	}
	if fresh, ok := w.own("own2"); !ok || !effect(fresh.told()) || len(w.a.grants) != before+1 {
		t.Fatalf("a new write behind the retry: granted %v, %+v", ok, fresh.told())
	}
	for _, name := range []string{"own0", "own1", "own2"} {
		if !w.shows(name) {
			t.Fatalf("the successor does not show %s", name)
		}
	}
}

// An own write that A's origin declined has no effect at the successor (part 9 of the
// transactions, item 2: DECLINE gives none). The first write is answered; the second is
// cancelled at A's origin before its grant comes, so the origin declines it, durably. The recovery reads both,
// the one as COMMIT and the other as DECLINE, and the successor shows the first only.
func TestADeclinedOwnWriteHasNoEffectAtTheSuccessor(t *testing.T) {
	w := newPowerWorld(t, 137, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	kept, _ := w.own("kept")
	if err := w.accepted(kept); err != nil {
		t.Fatal(err)
	}
	w.beforeGrant = func(x ownWrite) {
		if _, err := x.origin.Cancel(t.Context(), x.operation); err != nil {
			t.Logf("the cancel: %v", err)
		}
	}
	declined, granted := w.own("declined")
	w.beforeGrant = nil
	w.net.settle()
	w.cut(true)
	read, _ := w.readOwnWrites()
	if !granted || len(read) != 2 || !read[0].Commit || read[0].Operation != kept.operation || read[1].Commit || read[1].Operation != declined.operation {
		t.Fatalf("granted %v (%v, %+v); the recovery read %+v", granted, declined.err, declined.told(), read)
	}
	for _, n := range w.nodes {
		n.r.roles.cfg.runs.ownWrites = true
	}
	if !w.begin() || !w.shows("kept") || w.shows("declined") {
		t.Fatalf("the successor shows the answered write: %v, and the declined one: %v", w.shows("kept"), w.shows("declined"))
	}
}
