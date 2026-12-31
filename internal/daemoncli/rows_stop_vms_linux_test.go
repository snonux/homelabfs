package daemoncli

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

const (
	rowFar   = 150             // confirmed calls, each a change at least: far more than the 63 that A's view has room for
	rowStill = 3 * time.Minute // without a confirmation: the writes have ended
)

// The other half of R03: B goes down while the clients write, and stays down. A and C are healthy, so the clients of C go on, also when
// A's disk never got the last frames of B from B. Before PR 124 A's checkpoints stood still behind such a gap, and all writes ended 63
// changes later, until a takeover.
//
// "in order": B's daemon gets a SIGTERM in the middle of the writes of its own clients.
//
// "power cut": B loses its power. For some seconds before, it delivers no frame any more, neither to A nor to C, so what A's disk lacks
// does not hang on the moment. B's clients write on without the delivery and end just before the cut: a B that dies with a write of its own
// open stops all writes until a takeover, by design.
func TestLabRowPartnerStopsThreeVMs(t *testing.T) {
	t.Run("in order", func(t *testing.T) {
		x := newRowVMs(t)
		was := x.confirmed(1)
		x.gone[1] = true
		x.term(1)
		t.Logf("B has ended in order. From the command on its clients got %d confirmations, and these calls have no answer: %v", x.confirmed(1)-was, x.rowsOpen(1))
		x.goesOnFar()
		x.rowsShow(2, "bc")
	})
	t.Run("power cut", func(t *testing.T) {
		x := newRowVMs(t)
		x.on(1, nil, "touch "+x.client(1)+"/no-delivery")
		x.until("the end of B's delivery", func() error {
			if !strings.Contains(x.logs[1].String(), "delivers nothing "+x.letter(1)+"\n") {
				return fmt.Errorf("not yet")
			}
			return nil
		})
		before := x.copied(1, 0)
		x.rowsGoOn(1, 2)
		x.on(1, nil, "touch "+x.client(1)+"/hold "+x.client(1)+"/rows-hold")
		x.rests(1)
		x.gone[1] = true
		x.host("cut", 1)
		t.Log("B has lost its power, a moment after the last write of its clients")
		x.goesOnFar()
		// With no delivery, only A itself can have written them.
		if after := x.copied(1, 0); after <= before {
			t.Errorf("A has %d bytes of B's journal on its disk, and had %d as the delivery ended", after, before)
		} else {
			t.Logf("A wrote %d bytes of B's journal to its disk by itself", after-before)
		}
		x.rowsShow(2, "bc")
	})
}

// goesOnFar holds that the clients of C go on beyond the room of A's view, and that A's checkpoints do too.
func (x *takeoverVMs) goesOnFar() {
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
	from := x.confirmed(2)
	most, since, began := from, time.Now(), time.Now()
	for ; most < from+rowFar; time.Sleep(2 * time.Second) {
		if n := x.confirmed(2); n > most {
			most, since = n, time.Now()
		} else if time.Since(since) > rowStill {
			r, err := retired()
			x.t.Fatalf("the clients of C got %d confirmations after B was gone, and none for %v. The checkpoints of A: %+v, %v", most-from, rowStill, r, err)
		}
	}
	x.t.Logf("the clients of C got %d confirmations in %v after B was gone", most-from, time.Since(began).Round(time.Second))
	x.until("a checkpoint of A behind that", func() error {
		r, err := retired()
		if err == nil && (r.State != "OK" || r.LastPass != "" || r.Through <= first.Through) {
			err = fmt.Errorf("%+v, as B was gone %+v", r, first)
		}
		return err
	})
}
