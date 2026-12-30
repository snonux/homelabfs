package participant

import (
	"context"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func (c *fakeCarrier) fence(t *testing.T) record.FenceSaid {
	t.Helper()
	q := c.question()
	q.Payload = record.FenceAsk{Ask: id(c.asks), What: record.FenceJoins}
	c.in <- q
	select {
	case back := <-c.out:
		a, err := record.CheckFence(q, back)
		if err != nil {
			t.Fatalf("%v: %+v", err, back)
		}
		return a
	case err := <-c.ended:
		t.Fatalf("the session ended: %v", err)
	case <-time.After(patience):
		t.Fatal("no reply")
	}
	return record.FenceSaid{}
}

// An ask about what C3 needs passes by the door: etcd is not asked, nothing is written, and the node that keeps nothing says so.
func TestASessionBringsWhatC3Needs(t *testing.T) {
	etcd := nine()
	root, _, door := asked(t, etcd)
	s, w := sessionsOf(t, door)
	calls := root.n
	if a := dialled(t, s, controller).fence(t); a.State != record.FenceNotSaid || a.Detail != NoFence {
		t.Fatalf("%+v", a)
	}
	s, _ = sessionsOf(t, door)
	s.Fences(func(ctx context.Context, h record.ControlHeader, ask record.FenceAsk) record.FenceSaid {
		end, ok := ctx.Deadline()
		if left := time.Until(end); !ok || left <= 0 || left > door.limit-door.last() || h.Sender != controller || h.Authority != (record.Hash{9}) || ask.What != record.FenceJoins {
			t.Errorf("%v left, %+v, %+v", left, h, ask)
		}
		return record.FenceSaid{State: record.FenceTold, Bytes: []byte("the records")}
	})
	if a := dialled(t, s, controller).fence(t); a.State != record.FenceTold || string(a.Bytes) != "the records" {
		t.Fatalf("%+v", a)
	}
	if root.n != calls || len(etcd.reads) != 0 || w.count() != 0 {
		t.Fatalf("%d writes, %d reads of etcd, %d events", root.n-calls, len(etcd.reads), w.count())
	}
}
