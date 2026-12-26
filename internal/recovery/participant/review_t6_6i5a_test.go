package participant

// Review of T6 slice 6i-5a (e47d4a66): what a launch that serves tells an asker, and C82 to C84. See
// REVIEW-ad5-t6-5.md, part 20.

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// One without the right hears the same whether this launch served under the predecessor, holds it, has another or
// has no steps. The controller hears PERSON(other) of a served one, and what is unknown is named before that. It
// asks for a promise: a D3 is answered there since slice 6i-5b.
func TestReviewT66i5aServedIsToldToTheControllerOnly(t *testing.T) {
	_, d, door := behindDoor(t, noEmergency)
	s, _ := sessionsOf(t, door)
	r := under(t, requestTo(t, StepPromise, launch(nodeA, life1)))
	stranger, owner := dialled(t, s, launch(nodeC, life1)), dialled(t, s, controller)
	hash := r.Closes[0].Predecessor
	for _, state := range []struct {
		name, told string
		node       *Node
		served     bool
	}{{"held", "", d.node, false}, {"served", "PERSON(other)", d.node, true}, {"no steps", "PERSON(other)", nil, true}} {
		done, err := door.Shut(record.Hash{})
		if err != nil {
			t.Fatal(err)
		}
		door.node = state.node
		if state.served {
			door.Served(hash)
		}
		done(false)
		if body := stranger.refused(t, r); body.Name() != "PERSON(refused)" || body.Detail != "" {
			t.Fatalf("%s: %+v", state.name, body)
		}
		if state.told == "" {
			continue // the controller would stop it
		}
		if body := owner.refused(t, r); body.Name() != state.told {
			t.Fatalf("%s: %+v", state.name, body)
		}
	}
	if kept(d, StepPromise) != nil {
		t.Fatal("it was answered")
	}
}

// Finding 84, cured with C86 and turned round. The log says that lines were left out at the first of them, so its
// number is one. The others are told only if the same node is refused again after the minute. One that asks 200
// times under other names and goes away leaves that one line for good: so the line says that the number is what
// was left out so far, that there may be more, and when they are told.
func TestReviewT66i5aTheNumberIsWhatWasLeftOutSoFar(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	s, w := sessionsOf(t, door)
	r := under(t, requestTo(t, StepGate, launch(nodeA, life1)))
	const asks = 200
	for n := range asks {
		c := dialled(t, s, record.Launch{Node: id(nodeC), Incarnation: record.UUID{2: byte(n), 6: 0x40, 8: 0x80}})
		c.refused(t, r)
		_ = c.Close()
	}
	told := 0
	for _, l := range w.lines() {
		if _, n, is := strings.Cut(l, `"left out so far"=`); is {
			if !strings.Contains(l, "there may be more than this number, and they are told only if it is refused again after a minute") {
				t.Fatalf("it reads as if that were all: %s", l)
			}
			left, err := strconv.Atoi(strings.TrimSpace(n))
			if err != nil {
				t.Fatal(err)
			}
			told += left
		}
	}
	if told != 1 {
		t.Fatalf("%d of %d are told at once", told, asks-maxSaid)
	}
	// What brings the rest out: a refusal of the same node a minute later.
	_, left := s.saysNow(record.Launch{Node: id(nodeC)}, "x", time.Now().Add(2*sayAgain))
	if left != asks-maxSaid-1 {
		t.Fatalf("%d are told later", left)
	}
}

// C82 when the daemon ends: a bad message that was read is told, and the end is still named. One that comes
// when nobody reads any more is not.
func TestReviewT66i5aABadMessageAtTheEndOfTheDaemon(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	s, w := sessionsOf(t, door)
	r := under(t, requestTo(t, StepGate, launch(nodeA, life1)))
	c := dialled(t, s, controller)
	_ = c.Close()
	if err := c.over(t); err != nil {
		t.Fatal(err)
	}
	again := &fakeCarrier{Ends: c.Ends, in: make(chan record.NormalControl), done: make(chan struct{})}
	ctx, end := context.WithCancel(t.Context())
	read := make(chan error, 1)
	go func() { read <- s.Serve(ctx, again.Ends, endsBeside{again, end}) }()
	m := again.message(r)
	m.Header.Session = id(0x7e)
	again.in <- m
	if err := <-read; !errors.Is(err, ErrProtocol) || !errors.Is(err, context.Canceled) || w.count() != 1 {
		t.Fatalf("%v, %d events", err, w.count())
	}
}

// endsBeside has the daemon end right as a message was read.
type endsBeside struct {
	*fakeCarrier
	end func()
}

func (c endsBeside) Receive(ctx context.Context) (record.NormalControl, error) {
	m, err := c.fakeCarrier.Receive(ctx)
	c.end()
	return m, err
}
