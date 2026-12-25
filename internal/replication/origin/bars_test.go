package origin

import (
	"errors"
	"testing"
)

// C47 (T6 slice 6i-1, task ad5): the end of the session bars the DECLINE of a stopped origin,
// whichever of the two comes first, by each way to one, and no return of the session lifts it.
func TestNoDeclineOnceTheSessionOfAStoppedOriginEnded(t *testing.T) {
	for _, order := range []string{"stop, end", "end, stop", "stop unheard, end", "end, stop unheard"} {
		t.Run(order, func(t *testing.T) {
			w := newWorld(t)
			right := w.rightOf(&floor{})
			w.o.cfg.Right = right
			w.staged(0xad, 1)
			session := w.o.cfg.Session
			hears := func() { _, _ = w.o.Submit(ctx, w.request(0xae)) }
			switch order {
			case "stop, end":
				right.Stop()
				hears()
				w.o.Away(session)
			case "end, stop":
				w.o.Away(session)
				right.Stop()
				w.o.mu.Lock()
				w.o.stop(errStop) // as whoever watches the right does
				w.o.mu.Unlock()
			case "stop unheard, end":
				right.Stop()
				w.o.Away(session)
			default:
				w.o.Away(session)
				right.Stop()
			}
			for _, back := range []bool{false, true} {
				if back && w.o.Return(uid(0xc7), w.cut()) == nil {
					t.Fatal("the session came back with an operation in doubt")
				}
				_, err := w.o.Cancel(ctx, uid(0xad))
				open, drained := w.o.Drain(ctx)
				if st, _ := w.o.Status(uid(0xad)); len(w.source.frames) != 1 || st.State != Staged || open != 1 || !errors.Is(err, ErrAway) || !errors.Is(drained, ErrAway) {
					t.Fatalf("back %v: %d frames, %v, %d open, %v, %v", back, len(w.source.frames), st.State, open, err, drained)
				}
			}
		})
	}
}

// The end of another session, one that was replaced, bars nothing, and nor does a second stop.
func TestTheEndOfAnOldSessionBarsNothing(t *testing.T) {
	w := newWorld(t)
	right := w.rightOf(&floor{})
	w.o.cfg.Right = right
	w.staged(0xad, 1)
	right.Stop()
	_, _ = w.o.Submit(ctx, w.request(0xae))
	w.o.Away(uid(0xc9))
	w.o.mu.Lock()
	w.o.stop(errStop)
	w.o.mu.Unlock()
	if st, err := w.o.Cancel(ctx, uid(0xad)); err != nil || st.State != Declined {
		t.Fatal(st.State, err)
	}
}

// C74 (finding 73): the return takes the right as every step does, so either it is over before the
// takeover step has drained the right, or it does not happen. An origin that keeps its operations
// over a session has one in doubt then, and declines it no more.
func TestASessionThatReturnsTakesTheRight(t *testing.T) {
	w := newWorld(t)
	w.o.cfg.Resume = true
	right := &countedRight{stopped: make(chan struct{})}
	w.o.cfg.Right = right
	w.staged(0xad, 1)
	w.o.Away(w.o.cfg.Session)
	before := right.taken
	if err := w.o.Return(uid(0xc1), w.cut()); err != nil || right.taken != before+1 || right.held != 0 {
		t.Fatalf("%v, taken %d times, %d held", err, right.taken-before, right.held)
	}
	w.o.Away(uid(0xc1))
	close(right.stopped)
	right.gone = errStop
	for range 2 {
		if err := w.o.Return(uid(0xc2), w.cut()); !errors.Is(err, ErrStopped) || w.o.cfg.Session != uid(0xc1) || right.held != 0 {
			t.Fatalf("%v, session %v, %d held", err, w.o.cfg.Session, right.held)
		}
		if _, err := w.o.Cancel(ctx, uid(0xad)); !errors.Is(err, ErrAway) || len(w.source.frames) != 1 {
			t.Fatalf("%v, %d frames", err, len(w.source.frames))
		}
	}
	if err := w.o.Blocked(); !errors.Is(err, ErrStopped) {
		t.Fatal(err) // the status says the stop, not a session that could come back
	}
}

// countedRight counts who has it.
type countedRight struct {
	stopped     chan struct{}
	gone        error
	taken, held int
}

func (r *countedRight) Admit() (func(), error) {
	if r.gone != nil {
		return nil, r.gone
	}
	r.taken++
	r.held++
	return func() { r.held-- }, nil
}

func (r *countedRight) Stopped() <-chan struct{} { return r.stopped }
