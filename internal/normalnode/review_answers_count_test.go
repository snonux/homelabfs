package normalnode

import (
	"context"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Beside writes of two nodes, transactions, declined writes, new sessions and starts somebody looks at A all the time, under its stream lock:
// what the view counts is never less than what the table has, and what is below the floor is in no list of A any more, so no claim and no
// slot of the memory role still needs its answer. A reader that names any cut that was ever published is never refused, whatever goes meanwhile.
func TestReviewAnswersTheCountCoversTheTable(t *testing.T) {
	w := newDueWorldOver(newNamedWorld(t, 9710, 10, 60))
	cl := w.closure()
	stop, done := make(chan struct{}), make(chan struct{})
	looks, most, dropped := 0, 0, uint64(0)
	go func() {
		defer close(done)
		var cuts []record.SelectedRef
		reads := cl.readConfig().History
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := cl.serial.Sequence(context.Background(), func(context.Context) error {
				cl.published.mu.Lock()
				entries, floor := len(cl.published.serials), cl.published.floor
				cl.published.mu.Unlock()
				use := cl.view.Ledger()
				if use.IDs < entries || entries > use.Limit || floor < dropped {
					t.Errorf("%d answers from slot %d on, and the view counts %+v", entries, floor, use)
				}
				for _, c := range cl.view.Claims() {
					if c.Evidence != nil && c.Stage.Slot.Serial < floor {
						t.Errorf("the view has a claim of slot %d, and the answers below %d went", c.Stage.Slot.Serial, floor)
					}
				}
				for _, s := range cl.recipient.Settled() {
					if s.Slot.Serial < floor {
						t.Errorf("the memory role has slot %d, and the answers below %d went", s.Slot.Serial, floor)
					}
				}
				most, dropped = max(most, entries), floor
				return nil
			}); err != nil {
				t.Error(err)
				return
			}
			if cut, ok := cl.published.Newest(); ok && (len(cuts) == 0 || cuts[len(cuts)-1] != cut) {
				cuts = append(cuts, cut)
			}
			for _, cut := range cuts { // as ReadServer.verify asks
				if got, ok := reads.PublishedAt(cut.Slot.Serial); ok && got != cut || !ok && cut.Slot.Serial >= reads.PublishedBelow() {
					t.Errorf("a reader that names slot %d is refused", cut.Slot.Serial)
				}
			}
			looks++
			time.Sleep(time.Millisecond)
		}
	}()
	w.open()
	for n := range 10 {
		w.move(0)
		w.writes(2)
		if n%3 == 1 {
			w.declined()
			w.reopen()
		}
		if n%4 == 2 {
			w.reopen9f(roleC)
		}
	}
	w.until("the floor", func() bool { return cl.published.PublishedBelow() > 40 })
	close(stop)
	<-done
	t.Logf("%d looks, at the most %d answers, the floor at %d, the newest %v", looks, most, dropped, w.head())
}

// PUBLISHED of a write of B is lost, and its session lives on, so B's word about its answers stays below that slot. Nobody else waits for it:
// A's view gives its claims up, the starts go on, the transactions have room, and the answer comes with B's next session.
func TestReviewAnswersOneAwaitedHoldsNobodyUp(t *testing.T) {
	for _, role := range []int{roleB, roleC} {
		t.Run(fmt.Sprint("node ", role), func(t *testing.T) {
			w := newDueWorldOver(newNamedWorld(t, 9720+uint64(role), 10, 200)) //nolint:gosec // small
			cl := w.closure()
			w.open()
			w.writes(2)
			at := w.loses9f(role)
			lost := w.asks9f(role, "lost")
			if s := lost.status(); at.lose.Load() || s.State != origin.Resulted {
				t.Fatalf("%+v, %v", s, lost.err)
			}
			w.nodes[roleA].r.roles.cfg.runs.starts.lateSlots = 10
			slot := cl.view.Selected().Slot.Serial
			last := func() uint64 { k, _ := w.stores[roleA].Last(); return k.Serial }
			from, began := last(), time.Now()
			for range 12 {
				w.move(0)
				w.writes(1)
			}
			w.until("starts above the awaited slot", func() bool { return last() > slot+20 && w.svc[roleA].current().starts.retired > slot+20 })
			if below := cl.published.PublishedBelow(); below > slot || cl.published.complete(slot) == nil {
				t.Errorf("slot %d is awaited, and the answers below %d went", slot, below)
			}
			t.Logf("slot %d: starts from %d to %d in %v, %d answers, %d bytes at B", slot, from, last(), time.Since(began), len(cl.published.serials), cl.machine.RunBytes())
			w.until("room at B", func() bool { return cl.machine.RunBytes() < 400_000 }) // all twelve are over 700,000
			w.until("word of the node that awaits it", func() bool {
				return w.reported(roleA, fmt.Sprintf("WAITING(answers): A keeps the answers of each change since slot %d ", slot))
			})
			w.reopen9f(role)
			if s := lost.status(); s.State != origin.Replied {
				t.Errorf("behind a new session: %+v", s)
			}
			w.until("the answers of before", func() bool { return cl.published.PublishedBelow() > slot+20 })
		})
	}
}

// What the table says of a result of each kind once the slots below 3 went: only one at or below the last result that went of this very writer
// counts as answered. One of a later slot, of another launch or journal, or of another kind does not, and is looked at as before.
func TestReviewAnswersHasOnlyWhatWent(t *testing.T) {
	c, first := answersWorld(t, 9730)
	p := c.closureOfA().published
	one, three := first[1].ref(t), first[3].ref(t)
	if p.has(one) || p.has(three) {
		t.Fatal("before anything went")
	}
	p.dropBelow(3)
	later, launch, journal, kind := one, one, one, one
	later.Sequence++
	launch.Creator.Incarnation = fsapi.UUID{15: 1}
	journal.Stream.Journal = fsapi.UUID{15: 1}
	kind.Kind = record.NormalChoiceKind
	for name, r := range map[string]struct {
		ref  record.NormalRef
		want bool
	}{"that of slot 1": {one, true}, "that of slot 3": {three, false}, "a later one": {later, false}, "another launch": {launch, false}, "another journal": {journal, false}, "a choice": {kind, false}} {
		if got := p.has(r.ref); got != r.want {
			t.Errorf("%s: %t", name, got)
		}
	}
	if a, err := p.resultAt(three); a == nil || err != nil {
		t.Errorf("slot 3: %v, %v", a, err)
	}
}
