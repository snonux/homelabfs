package daemoncli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

const (
	rowFar   = 150             // confirmed calls, each a change at least: far more than the 63 that A's view has room for
	rowStill = 6 * time.Minute // without a confirmation: the writes have ended. A pass that failed comes again after a minute
)

// The other half of R03: B goes down while the clients write, and stays down. A and C are healthy, so the clients of C go on, also when
// A's disk never got the last frames of B from B. Before PR 124 A's checkpoints stood still behind such a gap, and all writes ended at
// most 63 changes later, until a takeover.
//
// "in order": B's daemon gets a SIGTERM in the middle of the writes of its own clients. This shows only that all goes on: the old code
// did so too, if the last delivery came just before the end.
//
// "power cut": B loses its power, and A's disk lacks frames of its last writes. For that it delivers nothing any more, neither
// to A nor to C, a moment before, and only one of its clients writes then: after 16 changes A makes a checkpoint, and fills its
// copy while B still lives. That client has just ended as the power goes, as a B that dies with a write of its own open stops all writes until a
// takeover, by design. The clients of C write on at once.
func TestLabRowPartnerStopsThreeVMs(t *testing.T) {
	t.Run("in order", func(t *testing.T) {
		x := newRowVMs(t)
		was := x.confirmed(1)
		x.gone[1] = true
		x.term(1)
		t.Logf("B has ended in order. From the command on its clients got %d confirmations, and these calls were not confirmed: %v", x.confirmed(1)-was, x.rowsOpen(1))
		x.goesOnFar(2)
		x.holdsAll()
		x.rowsShow(2, "bc")
	})
	t.Run("power cut", func(t *testing.T) {
		x := newRowVMs(t)
		for _, m := range []int{1, 2} {
			x.on(m, nil, "touch "+x.client(m)+"/hold "+x.client(m)+"/rows-hold")
		}
		x.rests(2)
		x.restsWell(1)
		x.on(1, nil, "touch "+x.client(1)+"/no-delivery")
		x.until("the end of B's delivery", func() error {
			if !strings.Contains(x.logs[1].String(), "delivers nothing "+x.letter(1)+"\n") {
				return fmt.Errorf("not yet")
			}
			return nil
		})
		var before []string
		var lacks admin.LagEntry
		for round := 1; ; round++ { // a checkpoint of A comes after 16 changes, so it can fall into one round, but not into the next one
			before = x.copies(1, 0)
			x.on(1, nil, "rm "+x.client(1)+"/rows-hold")
			x.rowsGoOn(1, 2)
			x.on(1, nil, "touch "+x.client(1)+"/rows-hold")
			x.rests(1)
			lacks = x.behind(1, 0)
			n := len(newIn(x.copies(1, 0), before))
			if n == 0 {
				break
			}
			t.Logf("round %d: A filled its copy with %d frames while B lived", round, n)
			if round == 3 {
				t.Fatal("A's disk has the last frames of B each time")
			}
		}
		x.gone[1] = true
		x.host("cut", 1)
		t.Logf("B has lost its power, a moment after the last write of its clients. A's disk lacked %d frames of its journal, as far as B knew", lacks.FramesBehind)
		x.on(2, nil, "rm "+x.client(2)+"/hold "+x.client(2)+"/rows-hold")
		x.goesOnFar(2)
		// Only A itself can have written them.
		if n := len(newIn(x.copies(1, 0), before)); n == 0 {
			t.Error("A's disk still lacks the last frames of B")
		} else {
			t.Logf("A wrote %d frames of B's journal to its disk by itself", n)
		}
		x.holdsAll()
		x.rowsShow(2, "bc")
	})
}

// goesOnFar holds that the clients of node at, B or C, go on beyond the room of A's view, and that A's checkpoints do too.
func (x *takeoverVMs) goesOnFar(at int) {
	x.t.Helper()
	retired := func() (r admin.Retirement, err error) {
		lag, err := x.lag(0)
		if err == nil && lag.Retirement == nil {
			err = fmt.Errorf("no retirement in %+v", lag)
		}
		if err == nil {
			r = *lag.Retirement
		}
		return r, err
	}
	first, err := retired()
	if err != nil {
		x.t.Fatal(err)
	}
	from := x.confirmed(at)
	most, since, began := from, time.Now(), time.Now()
	for ; most < from+rowFar; time.Sleep(2 * time.Second) {
		if n := x.confirmed(at); n > most {
			most, since = n, time.Now()
		} else if time.Since(since) > rowStill {
			r, err := retired()
			x.t.Fatalf("the clients of %s got %d confirmations after the other node was gone, and none for %v. The checkpoints of A: %+v, %v. A's log has a wait for a slot, which can be another case: %v",
				x.names[at], most-from, rowStill, r, err, strings.Contains(x.logs[0].String(), "WAITING(slot-holder)"))
		}
	}
	x.t.Logf("the clients of %s got %d confirmations in %v after the other node was gone", x.names[at], most-from, time.Since(began).Round(time.Second))
	x.until("a checkpoint of A that is fine", func() error {
		r, err := retired()
		if err == nil && (r.State != "OK" || r.LastPass != "" || r.Through <= first.Through) {
			err = fmt.Errorf("%+v, as the node was gone %+v", r, first)
		}
		return err
	})
}

// copies are the frames of node of in its copies on the disk of node at, each a file.
func (x *takeoverVMs) copies(of, at int) []string {
	x.t.Helper()
	return strings.Fields(string(x.on(at, nil, "find "+x.dir+"/control -path '*/replica-v3/*"+x.configs[of].NodeID+"*' -type f")))
}

// newIn are the names in is that were not in was.
func newIn(is, was []string) []string {
	return slices.DeleteFunc(is, func(name string) bool { return slices.Contains(was, name) })
}
