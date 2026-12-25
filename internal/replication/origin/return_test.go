package origin

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

var nextSession = uid(0xc1)

// cut is the newest slot that the origin replied for.
func (w *world) cut() *record.SelectedRef {
	w.o.mu.Lock()
	defer w.o.mu.Unlock()
	return w.o.newest()
}

func (w *world) deny(op, state uint8, session record.UUID) {
	c := w.published(record.NormalRef{}, record.NormalRef{}, record.SelectedRef{})
	c.Header.Session, c.Payload = session, record.RequestReply{Operation: uid(op), State: state}
	w.o.Refused(c)
}

// wantStays requires that the origin takes nothing and that Return refuses.
func (w *world) wantStays(cut *record.SelectedRef) {
	w.t.Helper()
	if err := w.o.Return(nextSession, cut); !errors.Is(err, ErrBlocked) {
		w.t.Fatalf("return: %v", err)
	}
	if _, err := w.o.Submit(ctx, w.request(0xee)); !errors.Is(err, ErrBlocked) || w.o.Blocked() == nil {
		w.t.Fatalf("submit after a refused return: %v", err)
	}
	if w.o.cfg.Session == nextSession {
		w.t.Fatal("bound to the next session")
	}
}

func TestReturnWithNothingInDoubt(t *testing.T) {
	w := newWorld(t)
	w.complete(0xad, 1)
	if err := w.o.Return(nextSession, w.cut()); err == nil {
		t.Fatal("returned before the session ended")
	}
	w.o.Away(uid(0xc0))
	if _, err := w.o.Submit(ctx, w.request(0xae)); !errors.Is(err, ErrBlocked) || !errors.Is(err, ErrAway) {
		t.Fatalf("submit while away: %v", err)
	}
	if err := w.o.Return(nextSession, w.cut()); err != nil {
		t.Fatal(err)
	}
	w.o.Away(uid(0xc0)) // the late hook of the session before
	if err := w.o.Blocked(); err != nil {
		t.Fatalf("the session before gated the next one: %v", err)
	}
	// A finished claim is still the same claim; a new one goes out on the new
	// session, and nothing of the old session is taken.
	if st, err := w.o.Submit(ctx, w.request(0xad)); err != nil || st.State != Replied {
		t.Fatalf("retry of a finished claim: %+v %v", st, err)
	}
	if _, err := w.o.Submit(ctx, w.request(0xae)); err != nil {
		t.Fatal(err)
	}
	if h := w.peer.sent[len(w.peer.sent)-1].control.Header; h.Session != nextSession {
		t.Fatalf("REQUEST on session %v", h.Session)
	}
	frame, grant := w.grant(0xae, 2, nil)
	if err := w.o.HandleGrant(ctx, frame); err != nil {
		t.Fatal(err)
	}
	if err := w.o.HandlePublished(ctx, w.published(grant, grant, *w.cut())); !errors.Is(err, ErrRefused) {
		t.Fatalf("PUBLISHED of the session before: %v", err)
	}
}

func TestReturnWithADeniedOperation(t *testing.T) {
	for _, state := range []uint8{replyDenied, replyBusy, replyUnsupported} {
		w := newWorld(t)
		if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
			t.Fatal(err)
		}
		w.deny(0xad, state, uid(0xc0))
		frame, _ := w.grant(0xad, 1, nil)
		if err := w.o.HandleGrant(ctx, frame); !errors.Is(err, ErrRefused) || len(w.source.kinds(t)) != 0 {
			t.Fatalf("grant after a denial: %v", err)
		}
		w.o.Away(uid(0xc0))
		if err := w.o.Return(nextSession, nil); err != nil {
			t.Fatalf("state %d: %v", state, err)
		}
	}
}

// Every state between Submit and Replied, and every unfinished barrier, keeps
// the origin gated, also when M's cut would cover everything.
func TestReturnRefusesWhatIsInDoubt(t *testing.T) {
	for name, prepare := range map[string]func(w *world){
		"submitted": func(w *world) { _, _ = w.o.Submit(ctx, w.request(0xad)) },
		"denied on another session": func(w *world) {
			_, _ = w.o.Submit(ctx, w.request(0xad))
			w.deny(0xad, replyDenied, uid(0xc9))
		},
		"answered but not denied": func(w *world) {
			_, _ = w.o.Submit(ctx, w.request(0xad))
			w.deny(0xad, 1, uid(0xc0))
		},
		"cancelled": func(w *world) {
			_, _ = w.o.Submit(ctx, w.request(0xad))
			_, _ = w.o.Cancel(ctx, uid(0xad))
		},
		"staged": func(w *world) { w.staged(0xad, 1) },
		"denied after the grant": func(w *world) {
			w.staged(0xad, 1)
			w.deny(0xad, replyDenied, uid(0xc0))
		},
		"declined": func(w *world) {
			w.staged(0xad, 1)
			_, _ = w.o.Cancel(ctx, uid(0xad))
		},
		"committed": func(w *world) { w.commit() },
		"resulted": func(w *world) {
			grant, choice := w.commit()
			_, accepted := w.accept(0xad, 1, grant, 2, choice, choice.Sequence)
			sel, _ := w.selection(0xad, 1, grant, choice, accepted, 1)
			if err := w.o.HandleSelection(ctx, sel); err != nil {
				w.t.Fatal(err)
			}
		},
		"barrier submitted": func(w *world) { _, _ = w.o.SubmitBarrier(ctx, uid(0xb1), FileSync) },
		"barrier synced":    func(w *world) { w.syncedBarrier(uid(0xb1)) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			prepare(w)
			w.o.Away(uid(0xc0))
			all := w.cut()
			if all == nil {
				all = &record.SelectedRef{Slot: w.slot(99)}
			}
			w.wantStays(all)
			w.wantStays(all) // and so does the session after that
		})
	}
}

// commit drives op 0xad to its durable COMMIT.
func (w *world) commit() (grant, choice record.NormalRef) {
	w.t.Helper()
	grant, _ = w.staged(0xad, 1)
	prepared, _ := w.accept(0xad, 1, grant, 1, grant, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); err != nil {
		w.t.Fatal(err)
	}
	_, choice = w.source.last(w.t)
	return grant, choice
}

// Finished barriers are not in doubt.
func TestReturnWithFinishedBarriers(t *testing.T) {
	w := newWorld(t)
	_, ref := w.syncedBarrier(uid(0xb1))
	if err := w.o.HandleBarrierDone(ctx, uid(0xb1), &ref, fsapi.OK); err != nil {
		t.Fatal(err)
	}
	if _, err := w.o.SubmitBarrier(ctx, uid(0xb2), FileSync); err != nil {
		t.Fatal(err)
	}
	if err := w.o.HandleBarrierDone(ctx, uid(0xb2), nil, fsapi.Unavailable); err != nil {
		t.Fatal(err)
	}
	w.o.Away(uid(0xc0))
	if err := w.o.Return(nextSession, w.cut()); err != nil {
		t.Fatal(err)
	}
}

// An M that names less than it published gates for good, also when a later
// session names it again.
func TestReturnNeedsThePublishedCut(t *testing.T) {
	for name, edit := range map[string]func(*record.SelectedRef) *record.SelectedRef{
		"none":                    func(*record.SelectedRef) *record.SelectedRef { return nil },
		"an older slot":           func(c *record.SelectedRef) *record.SelectedRef { c.Slot.Serial--; return c },
		"another certificate":     func(c *record.SelectedRef) *record.SelectedRef { c.Certificate.Sequence++; return c },
		"another authority's cut": func(c *record.SelectedRef) *record.SelectedRef { c.Slot.Authority[0]++; c.Slot.Serial++; return c },
		"another sequencer's cut": func(c *record.SelectedRef) *record.SelectedRef {
			c.Slot.Sequencer.Incarnation[0]++
			c.Slot.Serial++
			return c
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.complete(0xad, 1)
			w.complete(0xae, 2)
			w.o.Away(uid(0xc0))
			c := *w.cut()
			w.wantStays(edit(&c))
			w.wantStays(w.cut())
		})
	}
	w := newWorld(t)
	w.complete(0xad, 1)
	w.o.Away(uid(0xc0))
	newer := *w.cut()
	newer.Slot.Serial += 5 // other origins went on meanwhile
	if err := w.o.Return(nextSession, &newer); err != nil {
		t.Fatal(err)
	}
}

// Return lifts no gate but the ended session's, in either order.
func TestReturnLiftsNoOtherGate(t *testing.T) {
	for name, revokeFirst := range map[string]bool{"revoked, then away": true, "away, then revoked": false} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.complete(0xad, 1)
			if !revokeFirst {
				w.o.Away(uid(0xc0))
			}
			w.o.Revoke(errors.New("released"))
			w.o.Away(uid(0xc0))
			w.wantStays(w.cut())
			if errors.Is(w.o.Blocked(), ErrAway) {
				t.Fatalf("a revoked origin is only away: %v", w.o.Blocked())
			}
		})
	}
	w := newWorld(t)
	w.source.fail = func(record.NormalRecord) bool { return true }
	_, _ = w.o.Submit(ctx, w.request(0xad))
	frame, _ := w.grant(0xad, 1, nil)
	if err := w.o.HandleGrant(ctx, frame); !errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	}
	w.o.Away(uid(0xc0))
	w.wantStays(&record.SelectedRef{Slot: w.slot(99)})
	if !errors.Is(w.o.Blocked(), ErrUncertain) {
		t.Fatalf("%v", w.o.Blocked())
	}
}

// Submit compares a claim under the first session and sends it on the current one, which Return
// writes. For the race detector.
func TestSubmitBesideReturn(t *testing.T) {
	w := newWorld(t)
	w.complete(0xad, 1)
	cut, again := w.cut(), w.request(0xad)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			if st, err := w.o.Submit(ctx, again); err != nil || st.State != Replied {
				t.Errorf("%+v, %v", st, err)
			}
		}
	}()
	session := uid(0xc0)
	for i := range byte(50) {
		w.o.Away(session)
		session = uid(0xd0 + i%8)
		if err := w.o.Return(session, cut); err != nil {
			t.Error(err)
		}
	}
	<-done
}
