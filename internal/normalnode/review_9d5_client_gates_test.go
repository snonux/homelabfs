package normalnode

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/transport"
)

// A recorded answer can still be given when both rights are gone. A new
// number must not borrow the recorded success or reach A.
func TestReview9d5ReplayAfterBothStops(t *testing.T) {
	w := newClientWorldLimited(t, 5870, ClientOptions{Numbered: true}, simLimits, withRights)
	c := w.clients[roleC]
	session, err := c.MutationSession()
	if err != nil {
		t.Fatal(err)
	}
	run := func(n uint64, name string) fsapi.Result {
		t.Helper()
		r := numberedRequest(t, c, record.RequestID{Session: session, Number: n}, fsapi.Cred{}, numberedCreate(w, name))
		_ = w.code(r)
		got, err := r.Completion().Wait(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := run(1, "before")
	if first.Code != fsapi.OK || first.Attr == nil {
		t.Fatal(first)
	}
	stopAndDrain(t, w.choiceOf(roleC))
	stopAndDrain(t, rightOf(t, w.nodes[roleA].r, fence.SequencerGate))
	frames := w.frames(roleC)
	if got := run(1, "before"); !reflect.DeepEqual(got, first) {
		t.Fatalf("replayed %+v want %+v", got, first)
	}
	if got := run(1, "after"); got.Code != fsapi.Invalid {
		t.Fatal(got)
	}
	if got := run(2, "after"); got.Code != fsapi.Unavailable {
		t.Fatal(got)
	}
	if w.net.requestsSent() != 1 || w.frames(roleC) != frames || w.published() != 1 {
		t.Fatal("new work after stop")
	}
}

// A drained sequencer cannot take the missing frame, even when it has
// DURABLE for that exact frame. Losing the session cannot free the cut.
func TestReview9d5LateBarrierAfterDrain(t *testing.T) {
	w := newClientWorldLimited(t, 5871, ClientOptions{Barriers: true, HolderWait: time.Hour}, simLimits, withRights)
	w.writes(roleC, "before")
	held := make(chan []byte, 1)
	w.net.lose.set(func(f transport.Frame) bool {
		ref, err := record.NormalReference(f.Body)
		if err != nil || ref.Kind != record.NormalBarrierKind {
			return false
		}
		held <- f.Body
		return true
	})
	q := reviewRootSync(w, roleC)
	var h record.ControlHeader
	var d record.Durable
	w.until("DURABLE", func() (ok bool) {
		w.machine(func(cl *closure) {
			s := cl.syncRoute
			if s.issued && s.durable != nil && s.frame == nil {
				h, d, ok = s.header, *s.durable, true
			}
		})
		return ok
	})
	raw := <-held
	ref, err := record.NormalReference(raw)
	if err != nil || ref != d.Last {
		t.Fatal(ref, err)
	}
	cl := w.closureOfA()
	stopAndDrain(t, rightOf(t, w.nodes[roleA].r, fence.SequencerGate))
	if err := cl.barrierData(t.Context(), h, ref, raw); !errors.Is(err, ErrGateStopped) {
		t.Fatalf("late DATA: %v", err)
	}
	w.away(roleC, w.ac)
	if code := w.code(q); code == fsapi.OK {
		t.Fatal("Sync completed after drain")
	}
	if err := cl.serial.quiet(func() error {
		s := cl.syncRoute
		if !s.issued || s.header != h || s.frame != nil || s.durable == nil || *s.durable != d || cl.machine.Quiescent() {
			t.Error("unconfirmed cut changed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
