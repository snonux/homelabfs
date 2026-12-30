package normalnode

import (
	"context"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// reviewAppend puts frames behind C's journal and builds the report again.
func (o *openSeal) reviewAppend(frames ...[]byte) {
	t := o.c.t
	t.Helper()
	stream := o.s.Reports[0].Stream
	src, err := segment.OpenRollingOriginSource(t.Context(), o.c.disks[roleC], stream, segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range frames {
		if _, err := src.Append(t.Context(), raw); err != nil {
			t.Fatal(err)
		}
	}
	o.reviewReport(func(s *recovery.Scan) {})
}

// reviewReport builds C's report over what change leaves of its journal.
func (o *openSeal) reviewReport(change func(*recovery.Scan)) {
	t := o.c.t
	t.Helper()
	stream := o.s.Reports[0].Stream
	scan, err := recovery.ScanStream(t.Context(), o.c.disks[roleC], stream, segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	change(&scan)
	hash, err := record.NormalAuthorityHash(o.c.authority)
	if err != nil {
		t.Fatal(err)
	}
	o.s.Reports, err = recovery.BuildReports(scan, recovery.ReportInput{Authority: hash, Previous: o.s.Old, Successor: o.s.Successor, Attempt: o.s.Attempt, Exclusion: o.s.Exclusion})
	if err != nil {
		t.Fatal(err)
	}
	o.tail = recovery.LastFrames(scan.Frames)
	o.ticket.report, o.ticket.proposal = o.s.Reports[0].Ref, o.s.Reports[0].Raw
}

func reviewHide(n int) func(*recovery.Scan) {
	return func(s *recovery.Scan) {
		s.Frames = s.Frames[:len(s.Frames)-n]
		last := s.Frames[len(s.Frames)-1].Ref
		s.Inspection.VerifiedThrough, s.Inspection.Last = last.Sequence, &last
	}
}

// The old launch itself had declined the open write. A completes that, and C's new launch
// writes the result without effect. It may not write a second choice.
func TestReviewOpenWriteOldDecline(t *testing.T) {
	for _, second := range []bool{false, true} {
		o := openSealWith(t, 0, 0)
		at := o.s.Reports[0].Payload.VerifiedThrough + 1
		o.reviewAppend(o.choice(o.write(), 2, at, o.x.old))
		if !o.seal(o.tail) {
			t.Fatal("no seal")
		}
		w := o.write()
		if second {
			if err := o.activate(o.choice(w, 2, at+2, o.x.successor)); err == nil {
				t.Fatal("two choices")
			}
			o.latched()
			continue
		}
		if err := o.activate(nil); err != nil {
			t.Fatal(err)
		}
		if err := o.ticket.finish(t.Context(), o.result(w, w.Choice, at+2, o.x.successor)); err != nil {
			t.Fatal(err)
		}
		if got := o.c.slots(); !slices.Equal(got, []string{"first", ""}) || !o.c.quiescent() {
			t.Fatalf("slots %q", got)
		}
	}
}

// C hides frames of its journal that A knows, or that A has only seen.
func TestReviewOpenWriteHiddenFrames(t *testing.T) {
	for _, tc := range []struct{ choices, results, hide int }{{1, 0, 1}, {1, 1, 1}, {1, 1, 2}, {1, 1, 3}, {0, 0, 1}} {
		o := openSealWith(t, tc.choices, tc.results)
		// On a busy machine the last message can have been C's word about its last frame. A was
		// never told of that frame then, and may seal without it.
		for told := false; !told; {
			stated, _ := o.a.stated.last(o.ticket.report.Stream)
			if told = tc.choices != 0 || stated.Sequence >= o.s.Reports[0].Payload.VerifiedThrough; !told {
				o = openSealWith(t, tc.choices, tc.results)
			}
		}
		next := o.a.serial.Next()
		o.reviewReport(reviewHide(tc.hide))
		if o.seal(o.tail) {
			t.Errorf("%+v: sealed", tc)
		}
		if o.a.serial.Next() != next {
			t.Errorf("%+v: A wrote", tc)
		}
		o.latched()
	}
}

// A sealed, and then the connection is lost, or A's right ends, at each later step. A
// second attempt with the same or a new report does not get another seal, and nothing is
// published afterwards.
func TestReviewOpenWriteLostBetweenTheSteps(t *testing.T) {
	for _, choices := range []int{0, 1} {
		for _, step := range []string{"sealed", "activated", "stopped", "stopped before"} {
			o := openSealWith(t, choices, 0)
			if !o.seal(o.tail) {
				t.Fatal("no seal")
			}
			at := o.ticket.report.Sequence + 1
			w, choice, decline := o.write(), o.write().Choice, []byte(nil)
			if choice == nil {
				decline = o.choice(w, 2, at, o.x.successor)
				choice = decline
				at++
			}
			if step == "stopped before" {
				stopAll(t, o.c.nodes[roleA].r, fence.SequencerGate)
				if err := o.activate(decline); err == nil {
					t.Fatal("activated without the right")
				}
				o.latched()
				continue
			}
			if step != "sealed" {
				if err := o.activate(decline); err != nil {
					t.Fatal(err)
				}
			}
			if step == "stopped" {
				raw := o.result(w, choice, at, o.x.successor)
				stopAll(t, o.c.nodes[roleA].r, fence.SequencerGate)
				if err := o.ticket.finish(t.Context(), raw); err == nil {
					t.Fatal("published without the right")
				}
				o.latched()
				continue
			}
			next := o.a.serial.Next()
			again := &openSeal{c: o.c, a: o.a, x: o.x, s: o.s, ticket: &RestartSeal{sessions: o.ticket.sessions}}
			again.x.tail = nil
			if out, err := again.a.firstPublishedSeal(t.Context(), again.x, again.s.Attestation, again.s.Reports[0].Raw, record.Time{}); err == nil && (out.Durable || out.Hold == recovery.Running) {
				t.Errorf("%s: a second seal", step)
			}
			if err := o.ticket.finish(t.Context(), o.s.Reports[0].Raw); err == nil {
				t.Errorf("%s: finished with a report", step)
			}
			if o.a.serial.Next() != next || o.c.quiescent() {
				t.Errorf("%s: A went on", step)
			}
			o.latched()
		}
	}
}

// A took C's result into its journal, but could not publish it: a reader held the view
// for longer than A waits. Then C is lost. Lab-mount.md: "A publishes it, if it had not".
func TestReviewOpenWriteResultAcceptedNotPublished(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for publishDrain")
	}
	var o *openSeal
	for k := int64(1); o == nil && k <= 14; k++ { // C has its result, and A does not know
		at := openSealAt(t, 9100+uint64(k), k)
		at.c.machine(func(a *closure) {
			if l, ok := a.machine.LeftBy(at.x.old); ok && l.Grant != nil && len(at.s.Reports[0].Payload.Results) == 2 {
				o = at
			}
		})
	}
	if o == nil {
		t.Fatal("no message leaves that")
	}
	w := o.write()
	look, err := o.a.view.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = o.a.serial.Sequence(t.Context(), func(ctx context.Context) error {
		if err := o.a.frames.Retain(mustRef(t, w.Result), w.Result); err != nil {
			return err
		}
		return o.a.endResult(ctx, w.Result)
	})
	t.Logf("A's step: %v after %v", err, time.Since(start))
	if err := look.Close(); err != nil {
		t.Fatal(err)
	}
	if !o.seal(o.tail) {
		t.Error("A refuses a write that C finished and A accepted")
		return
	}
	if err := o.activate(nil); err != nil {
		t.Error(err)
	}
}

func mustRef(t *testing.T, raw []byte) record.NormalRef {
	t.Helper()
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// Behind the adopted slot everything is as before: neither launch may choose or end
// another slot of the other one.
func TestReviewOpenWriteAdoptionIsForOneSlot(t *testing.T) {
	o := openSealWith(t, 0, 0)
	if !o.seal(o.tail) {
		t.Fatal("no seal")
	}
	w := o.write()
	f, err := record.DecodeNormal(o.ticket.raw)
	if err != nil {
		t.Fatal(err)
	}
	g, err := record.DecodeNormal(w.Fragment)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := record.AdoptionOf(f.Payload.(record.LifetimeSeal), g.Payload.(record.OriginFragment).GrantBytes)
	if !ok || !a.Declines() {
		t.Fatal("no adoption")
	}
	other := w.Grant.Slot
	other.Serial++
	old, next := o.x.old, o.x.successor
	for _, slot := range []record.OrderedSlot{other} {
		if a.Chooses(slot, old, next, 2) || a.Chooses(slot, next, old, 1) || a.Ends(slot, old, next) || a.Ends(slot, next, old) || a.Holds(slot, old, next) || a.Holds(slot, next, old) ||
			!a.Chooses(slot, next, next, 1) || !a.Ends(slot, next, next) || !a.Holds(slot, next, next) {
			t.Error("another slot")
		}
	}
	if s := w.Grant.Slot; a.Chooses(s, old, old, 1) || a.Chooses(s, old, old, 2) || a.Chooses(s, old, next, 1) || a.Ends(s, old, old) || !a.Chooses(s, old, next, 2) {
		t.Error("the slot itself")
	}
	var none *record.Adoption
	if s := w.Grant.Slot; none.Chooses(s, old, next, 2) || none.Ends(s, old, next) || none.Holds(s, old, next) || !none.Chooses(s, old, old, 1) || !none.Ends(s, old, old) || !none.Holds(s, old, old) {
		t.Error("nil")
	}
}
