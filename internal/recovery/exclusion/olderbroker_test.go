package exclusion_test

// A broker from before the question that takes a later start (task ad5; docs/spec/Takeover/04-rc14-rc15-rc04-accept-loss.md, "A later start of the guest").

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

var errNotRead = fmt.Errorf("%w: %w", exclusion.ErrRefused, exclusion.ErrNotUnderstood)

// older lets the broker be one from before the later start, or with first from before the restart of the host too.
func (b *bench) older(first bool) {
	b.rig.Before = func(_ string, sent any) error {
		if q, ok := sent.(codec.StopQuestion); ok && (q.LaterStart || first && q.HostBoot) {
			return errNotRead
		}
		return nil
	}
}

// lesser: n questions were read, none of which takes a later start, and each with a nonce of its own.
func (b *bench) lesser(n int, cold bool) {
	b.t.Helper()
	seen := map[any]bool{}
	for _, q := range b.rig.Asked {
		if q.LaterStart || q.HostBoot != cold || seen[q.Nonce] {
			b.t.Fatalf("%+v", q)
		}
		seen[q.Nonce] = true
	}
	if len(b.rig.Asked) != n {
		b.t.Fatal(len(b.rig.Asked), "questions were read")
	}
}

// At a cold start it is asked in the form that takes a restart of the host, and that proves what it did. A broker that knows only the first form
// waits, as it did.
func TestAnOlderBrokerAtAColdStart(t *testing.T) {
	for _, first := range []bool{false, true} {
		b := newBench(t)
		b.rig.PowerCut()
		b.rises(nodeA, 12, launch(nodeA, 42))
		b.older(first)
		c := b.attempt(9)
		if c.Cold = true; first {
			b.waits(c, 3, waitA, "older build")
			b.counts(0, 0, 0)
			b.rig.Before = nil
			b.finish(c)
			b.ordinaryCold()
			continue
		}
		b.finish(c)
		b.counts(1, 0, 0)
		b.lesser(1, true)
	}
}

func (b *bench) ordinaryCold() {
	b.t.Helper()
	if len(b.rig.Asked) == 0 || slices.ContainsFunc(b.rig.Asked, func(q codec.StopQuestion) bool { return !q.HostBoot || !q.LaterStart }) {
		b.t.Fatal("asked for less")
	}
}

// What only a later start proves waits at an older broker, and nothing is stopped for it. The next question has the new form again, so it goes on once the
// broker is a new one.
func TestTheNewFormIsAskedAgain(t *testing.T) {
	b := newBench(t)
	b.endsAndRises(nodeC, 14, newC)
	c := withC(b.attempt(9, daemonC), newC)
	b.older(false)
	b.waits(c, 3, waitC, "older build")
	b.counts(3, 0, 0)
	b.lesser(3, false)
	b.rig.Before, b.rig.Asked = nil, nil
	b.finish(c)
	b.ordinary()
}

// Only the word that it cannot read the question leads to the older form. Every other refusal, silence, and an answer that is none waits as before, and each
// question is in the new form.
func TestNoOtherWordAsksForLess(t *testing.T) {
	for name, bad := range map[string]error{
		"a refusal":     fmt.Errorf("%w: malformed", exclusion.ErrRefused),
		"no answer":     errAway,
		"still asked":   exclusion.ErrStillAsked,
		"not sent":      exclusion.ErrNotSent,
		"the time over": fmt.Errorf("%w: %w", exclusion.ErrStillAsked, errAway),
	} {
		b := newBench(t)
		asked := 0
		b.rig.Before = func(call string, sent any) error {
			if q, ok := sent.(codec.StopQuestion); !ok || !q.LaterStart {
				t.Errorf("%s: %s with %+v", name, call, sent)
			}
			asked++
			return bad
		}
		c := b.attempt(9)
		b.waits(c, 3, waitA, "gave no recorded stop")
		if b.counts(0, 0, 0); asked != 3 {
			t.Errorf("%s: asked %d times", name, asked)
		}
	}
}

// A carrier that is slower than a try: the older form lies there with one nonce until its answer comes, and no question in the new form takes its place.
func TestTheOlderFormIsWaitedFor(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	var sent []codec.StopQuestion
	b.rig.Before = func(_ string, x any) error {
		q, ok := x.(codec.StopQuestion)
		if !ok {
			return nil
		}
		if sent = append(sent, q); q.LaterStart {
			return errNotRead
		}
		return exclusion.ErrStillAsked
	}
	for range 3 {
		b.rig.Clock.Advance(time.Second)
		if _, err := b.exc.Exclude(t.Context(), c, id(nodeA)); takeover.WaitReason(err) != waitA || !errors.Is(err, exclusion.ErrStillAsked) {
			t.Fatal(err)
		}
	}
	if len(sent) != 4 || !sent[0].LaterStart || slices.ContainsFunc(sent[1:], func(q codec.StopQuestion) bool { return q.LaterStart || q.Nonce != sent[1].Nonce }) {
		t.Fatalf("%+v", sent)
	}
	b.older(false)
	b.waits(c, 1, waitA, "is stored")
	if b.lesser(1, false); b.rig.Asked[0].Nonce != sent[1].Nonce {
		t.Fatal("another question")
	}
	b.finish(c)
}

// Two launches of A at an older broker: its word about both is that no stop is recorded, and so none is ordered, as one stop would not prove both.
func TestAnOlderBrokerAndTwoLaunches(t *testing.T) {
	b := newBench(t)
	newA := launch(nodeA, 42)
	b.endsAndRises(nodeA, 12, newA)
	c := b.attempt(9, newA)
	b.older(false)
	b.waits(c, 3, waitA, "")
	b.counts(len(b.rig.Asked), 0, 0)
	if _, err := b.step(c); err == nil || !strings.Contains(err.Error(), "no stop proves both") || !strings.Contains(err.Error(), "older build") {
		t.Fatal(err)
	}
}
