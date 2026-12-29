package participant

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// question is what a controller sends before D1. It names what that one runs under, which may be anything.
func (c *fakeCarrier) question() record.NormalControl {
	c.asks++
	return record.NormalControl{Header: record.ControlHeader{Authority: record.Hash{9}, Closure: id(0x55), Sender: c.Peer, Receiver: c.Self, Session: c.Session},
		Payload: record.TakeoverQuestion{Ask: id(c.asks)}}
}

func (c *fakeCarrier) facts(t *testing.T, q record.NormalControl) record.TakeoverFacts {
	t.Helper()
	select {
	case back := <-c.out:
		f, err := record.CheckFacts(q, back)
		if err != nil {
			t.Fatalf("%v: %+v", err, back)
		}
		return f
	case err := <-c.ended:
		t.Fatalf("the session ended: %v", err)
	case <-time.After(patience):
		t.Fatal("no reply")
	}
	return record.TakeoverFacts{}
}

// A question gets what the node says, of the launch that serves it, and neither writes nor asks etcd. Without
// anything that looks the node says that.
func TestASessionSaysWhatTheNodeHas(t *testing.T) {
	etcd := nine()
	root, _, door := asked(t, etcd)
	s, w := sessionsOf(t, door)
	calls := root.n
	c := dialled(t, s, controller)
	q := c.question()
	c.in <- q
	if f := c.facts(t, q); f.State != record.FactsNotSaid || f.Detail == "" {
		t.Fatalf("%+v", f)
	}
	s, _ = sessionsOf(t, door)
	var asker record.Launch
	s.Tell(func(_ context.Context, a record.Launch) record.TakeoverFacts {
		asker = a
		return record.TakeoverFacts{State: record.FactsTold, By: launch(nodeA, life1), Registry: 7}
	})
	c = dialled(t, s, controller)
	for range 2 {
		q = c.question()
		c.in <- q
		if f := c.facts(t, q); f.State != record.FactsTold || f.Registry != 7 || asker != controller {
			t.Fatalf("%+v for %v", f, asker)
		}
	}
	if root.n != calls || len(etcd.reads) != 0 || w.count() != 0 {
		t.Fatalf("%d writes, %d reads of etcd, %d events", root.n-calls, len(etcd.reads), w.count())
	}
}

// The look has the time of an ask, less its last part, and hears that its asker has gone. A step is answered
// beside it, and no more than maxOpenAsks are open.
func TestAQuestionBesideOtherAsks(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	s, w := sessionsOf(t, door)
	begun, over := make(chan time.Duration, maxOpenAsks), make(chan error, maxOpenAsks)
	s.Tell(func(ctx context.Context, _ record.Launch) record.TakeoverFacts {
		end, _ := ctx.Deadline()
		begun <- time.Until(end)
		<-ctx.Done()
		over <- ctx.Err()
		return record.TakeoverFacts{State: record.FactsBusy, By: launch(nodeA, life1)}
	})
	c := dialled(t, s, controller)
	for range maxOpenAsks - 1 {
		c.in <- c.question()
		if left := <-begun; left <= 0 || left > door.limit-door.last() {
			t.Fatalf("a look has %v of %v", left, door.limit)
		}
	}
	if _, ok := c.asked(t, under(t, requestTo(t, StepGate, launch(nodeA, life1)))).(record.StepAnswer); !ok {
		t.Fatal("a step is not answered beside a look")
	}
	c.in <- c.question()
	<-begun
	c.in <- c.question()
	if err := c.over(t); !errors.Is(err, ErrProtocol) || w.count() != 1 {
		t.Fatalf("one too many: %v, %d events", err, w.count())
	}
	for range maxOpenAsks {
		if err := <-over; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}

// A question under a bad header, or twice under one name, is no controller's. What another launch looked for
// is never sent.
func TestABadQuestionEndsTheSession(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	for what, edit := range map[string]func(*record.NormalControl){
		"to another launch":  func(m *record.NormalControl) { m.Header.Receiver = launch(nodeA, life2) },
		"of another launch":  func(m *record.NormalControl) { m.Header.Sender = launch(nodeB, life2) },
		"of another session": func(m *record.NormalControl) { m.Header.Session = id(0x44) },
		"without a closure":  func(m *record.NormalControl) { m.Header.Closure = record.UUID{} },
		"an answer":          func(m *record.NormalControl) { m.Payload = record.TakeoverFacts{Ask: id(1)} },
	} {
		s, w := sessionsOf(t, door)
		s.Tell(func(context.Context, record.Launch) record.TakeoverFacts {
			t.Errorf("%s: it looked", what)
			return record.TakeoverFacts{}
		})
		c := dialled(t, s, controller)
		q := c.question()
		edit(&q)
		c.in <- q
		if err := c.over(t); !errors.Is(err, ErrProtocol) || w.count() != 1 || len(c.out) != 0 {
			t.Fatalf("%s: %v, %d events", what, err, w.count())
		}
	}
	s, _ := sessionsOf(t, door)
	s.Tell(func(context.Context, record.Launch) record.TakeoverFacts {
		return record.TakeoverFacts{State: record.FactsTold, By: launch(nodeA, life2), Registry: 1}
	})
	c := dialled(t, s, controller)
	c.in <- c.question()
	if err := c.over(t); err == nil || errors.Is(err, ErrProtocol) || len(c.out) != 0 {
		t.Fatalf("facts of another launch: %v", err)
	}
}
