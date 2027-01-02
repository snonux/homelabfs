package origin

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func resumeWorld(t *testing.T) *world {
	w := newWorld(t)
	w.o.cfg.Resume = true
	return w
}

// back ends the session and returns with nextSession, and gives what Resume then
// sends: the payloads, in order.
func (w *world) back() (out []any) {
	w.t.Helper()
	w.o.Away(w.o.cfg.Session)
	if err := w.o.Return(nextSession, w.cut()); err != nil {
		w.t.Fatal(err)
	}
	from := w.peer.count()
	if err := w.o.Resume(ctx); err != nil {
		w.t.Fatal(err)
	}
	for _, s := range w.peer.sent[from:] {
		if s.control != nil {
			if s.control.Header.Session != nextSession {
				w.t.Fatalf("%T on session %v", s.control.Payload, s.control.Header.Session)
			}
			out = append(out, s.control.Payload)
			continue
		}
		r, err := record.DecodeNormal(s.frame)
		if err != nil {
			w.t.Fatal(err)
		}
		out = append(out, r.Payload)
	}
	from = w.peer.count()
	if err := w.o.Resume(ctx); err != nil || w.peer.count() != from {
		w.t.Fatalf("a second Resume sent again: %v", err)
	}
	return out
}

func (w *world) cancelReply(op, state uint8, session record.UUID) error {
	c := w.published(record.NormalRef{}, record.NormalRef{}, record.SelectedRef{})
	c.Header.Session, c.Payload = session, record.CancelReply{Operation: uid(op), State: state}
	return w.o.HandleCancelReply(c)
}

func names(payloads ...any) (out []string) {
	for _, p := range payloads {
		out = append(out, fmt.Sprintf("%T", p))
	}
	return out
}

// What goes out again in each state. Nothing is appended for it, and a REQUEST
// is never repeated: it is cancelled.
func TestResumeSendsWhatIsInDoubt(t *testing.T) {
	fragment, choice, result := record.OriginFragment{}, record.OriginChoice{}, record.NormalResult{}
	cancel, durable := record.Cancel{}, record.Durable{}
	for name, c := range map[string]struct {
		prepare func(w *world)
		want    []string
		state   State
	}{
		"nothing":   {func(w *world) { w.complete(0xad, 1) }, nil, Replied},
		"submitted": {func(w *world) { _, _ = w.o.Submit(ctx, w.request(0xad)) }, names(cancel), Cancelled},
		"cancelled": {func(w *world) {
			_, _ = w.o.Submit(ctx, w.request(0xad))
			_, _ = w.o.Cancel(ctx, uid(0xad))
		}, names(cancel), Cancelled},
		"staged": {func(w *world) { w.staged(0xad, 1) }, names(fragment, durable), Staged},
		"declined": {func(w *world) {
			w.staged(0xad, 1)
			_, _ = w.o.Cancel(ctx, uid(0xad))
		}, names(fragment, choice, durable), Declined},
		"committed": {func(w *world) { w.commit() }, names(fragment, choice, durable), Committed},
		"resulted":  {func(w *world) { w.resulted() }, names(result, durable), Resulted},
	} {
		t.Run(name, func(t *testing.T) {
			w := resumeWorld(t)
			c.prepare(w)
			before := len(w.source.kinds(t))
			if got := names(w.back()...); !slices.Equal(got, c.want) {
				t.Fatalf("sent %v, want %v", got, c.want)
			}
			if st, _ := w.o.Status(uid(0xad)); st.State != c.state || len(w.source.kinds(t)) != before {
				t.Fatalf("state %v after %d new frames", st.State, len(w.source.kinds(t))-before)
			}
		})
	}
}

// resulted drives op 0xad to its durable result.
func (w *world) resulted() (grant record.NormalRef, selected record.SelectedRef) {
	w.t.Helper()
	grant, choice := w.commit()
	_, accepted := w.accept(0xad, 1, grant, 2, choice, choice.Sequence)
	sel, ref := w.selection(0xad, 1, grant, choice, accepted, 1)
	if err := w.o.HandleSelection(ctx, sel); err != nil {
		w.t.Fatal(err)
	}
	return grant, record.SelectedRef{Slot: w.slot(1), Certificate: ref}
}

// The answers that A gives a second time finish a resumed operation, on the new
// session alone.
func TestResumedOperationFinishes(t *testing.T) {
	w := resumeWorld(t)
	grant, selected := w.resulted()
	_, result := w.source.last(t)
	w.back()
	pub := w.published(grant, result, selected)
	if err := w.o.HandlePublished(ctx, pub); !errors.Is(err, ErrRefused) {
		t.Fatalf("PUBLISHED of the session before: %v", err)
	}
	pub.Header.Session = nextSession
	if err := w.o.HandlePublished(ctx, pub); err != nil {
		t.Fatal(err)
	}
	accepted, _ := w.accept(0xad, 1, grant, 3, result, result.Sequence)
	if err := w.o.HandleAcceptance(ctx, accepted); err != nil {
		t.Fatal(err)
	}
	if st, err := w.o.Wait(ctx, uid(0xad)); err != nil || st.State != Replied || st.NoEffect {
		t.Fatalf("%+v, %v", st, err)
	}
	if op := w.o.ops[uid(0xad)]; op.own != nil {
		t.Fatal("a finished operation keeps its frames")
	}
}

// A cancelled request ends at A's answer. A grant that A sends all the same is
// declined, never committed.
func TestResumedRequestIsWithdrawnOrDeclined(t *testing.T) {
	for _, state := range []uint8{cancelWithdrawn, cancelUnknown} {
		w := resumeWorld(t)
		if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
			t.Fatal(err)
		}
		w.back()
		if err := w.cancelReply(0xad, state, uid(0xc0)); !errors.Is(err, ErrRefused) || w.o.open() != 1 {
			t.Fatalf("a reply of the session before: %v", err)
		}
		if err := w.cancelReply(0xad, state, nextSession); err != nil {
			t.Fatal(err)
		}
		if st, err := w.o.Wait(ctx, uid(0xad)); err != nil || !st.Withdrawn || w.o.open() != 0 || w.o.expected != 0 {
			t.Fatalf("%+v, %v; %d open, room for %d", st, err, w.o.open(), w.o.expected)
		}
		frame, _ := w.grant(0xad, 1, nil)
		if err := w.o.HandleGrant(ctx, frame); err != nil {
			t.Fatal(err)
		}
		r, _ := w.source.last(t)
		st, _ := w.o.Status(uid(0xad))
		if _, choice := r.Payload.(record.OriginChoice); !choice || st.State != Declined || st.Withdrawn || w.o.expected != 0 {
			t.Fatalf("late grant: %T, %+v, room for %d", r.Payload, st, w.o.expected)
		}
	}
}

// GRANTED says only that the grant is on its way.
func TestCancelReplyGrantedKeepsTheDoubt(t *testing.T) {
	w := resumeWorld(t)
	_, _ = w.o.Submit(ctx, w.request(0xad))
	w.back()
	if err := w.cancelReply(0xad, 2, nextSession); err != nil || w.o.open() != 1 {
		t.Fatalf("%v, %d open", err, w.o.open())
	}
}

// A failed Resume leaves all to the next session.
func TestResumeAgainOnTheNextSession(t *testing.T) {
	w := resumeWorld(t)
	w.commit()
	w.o.Away(uid(0xc0))
	if err := w.o.Return(uid(0xc7), nil); err != nil {
		t.Fatal(err)
	}
	w.peer.fail = errors.New("the connection broke")
	if err := w.o.Resume(ctx); err == nil {
		t.Fatal("no error")
	}
	w.peer.fail = nil
	if got := w.back(); len(got) != 3 {
		t.Fatalf("sent %v", names(got...))
	}
}

// A missing cut gates as without Resume, and a barrier in doubt gates without it. With it
// a barrier is asked for (TestReturnEndsBarriers).
func TestResumeLiftsNoOtherGate(t *testing.T) {
	w := newWorld(t)
	_, _ = w.o.SubmitBarrier(ctx, uid(0xb1), FileSync)
	w.o.Away(uid(0xc0))
	w.wantStays(nil)
	w = resumeWorld(t)
	w.complete(0xad, 1)
	w.o.Away(uid(0xc0))
	w.wantStays(nil)
	from := w.peer.count()
	if err := w.o.Resume(ctx); err != nil || w.peer.count() != from {
		t.Fatalf("a gated origin sent: %v", err)
	}
}

// Drain cancels what is not committed and counts what is not closed.
func TestDrain(t *testing.T) {
	for name, c := range map[string]struct {
		prepare func(w *world)
		open    int
		last    any
		state   State
	}{
		"submitted": {func(w *world) { _, _ = w.o.Submit(ctx, w.request(0xad)) }, 1, record.Cancel{}, Cancelled},
		"staged":    {func(w *world) { w.staged(0xad, 1) }, 1, record.Durable{}, Declined},
		"committed": {func(w *world) { w.commit() }, 1, record.Durable{}, Committed},
		"denied": {func(w *world) {
			_, _ = w.o.Submit(ctx, w.request(0xad))
			w.deny(0xad, replyDenied, uid(0xc0))
		}, 0, record.Request{}, Submitted},
	} {
		w := resumeWorld(t)
		c.prepare(w)
		for range 2 {
			if n, err := w.o.Drain(ctx); n != c.open || err != nil {
				t.Fatalf("%s: %d open, %v", name, n, err)
			}
		}
		if last := w.peer.sent[len(w.peer.sent)-1]; last.control == nil || !slices.Equal(names(last.control.Payload), names(c.last)) {
			t.Errorf("%s: the last message is %+v", name, last)
		}
		if st, _ := w.o.Status(uid(0xad)); st.State != c.state {
			t.Errorf("%s: state %v", name, st.State)
		}
	}
	w := resumeWorld(t)
	w.staged(0xad, 1)
	w.o.Away(uid(0xc0))
	if n, err := w.o.Drain(ctx); n != 1 || !errors.Is(err, ErrBlocked) {
		t.Fatalf("a gated origin: %d, %v", n, err)
	}
}

// Review of 1d5, F3 and F6: only a REQUEST that surely did not leave is taken
// back; any other failed one is in doubt and is not sent again.
func TestSubmitWhoseSendFails(t *testing.T) {
	w := newWorld(t)
	w.peer.fail = ErrNotSent
	if _, err := w.o.Submit(ctx, w.request(0xad)); !errors.Is(err, ErrNotSent) {
		t.Fatal(err)
	}
	if _, known := w.o.Status(uid(0xad)); known || w.o.expected != 0 {
		t.Fatalf("known %v, room for %d", known, w.o.expected)
	}
	w.peer.fail = errors.New("the connection broke")
	if _, err := w.o.Submit(ctx, w.request(0xad)); err == nil {
		t.Fatal("no error")
	}
	w.peer.fail = nil
	if st, err := w.o.Submit(ctx, w.request(0xad)); err != nil || st.State != Submitted || w.peer.count() != 0 || w.o.expected != 1 {
		t.Fatalf("%+v, %v, %d sent", st, err, w.peer.count())
	}
	w.o.Away(uid(0xc0))
	w.wantStays(nil)
}

// F5: a denied operation gives its room back, once, and can be forgotten; one
// that is not denied cannot.
func TestDeniedOperationGivesItsRoomBack(t *testing.T) {
	w := newWorld(t)
	for _, op := range []byte{0xad, 0xae} {
		if _, err := w.o.Submit(ctx, w.request(op)); err != nil {
			t.Fatal(err)
		}
	}
	w.deny(0xad, replyDenied, uid(0xc0))
	w.deny(0xad, replyDenied, uid(0xc0))
	if w.o.expected != 1 {
		t.Fatalf("room for %d", w.o.expected)
	}
	if st, err := w.o.Submit(ctx, w.request(0xad)); err != nil || st.State != Submitted || w.peer.count() != 2 {
		t.Fatalf("a denied claim was sent again: %+v, %v", st, err)
	}
	w.o.Forget(uid(0xad))
	w.o.Forget(uid(0xae))
	if len(w.o.ops) != 1 || w.o.ops[uid(0xae)] == nil {
		t.Fatalf("%d operations", len(w.o.ops))
	}
}

// F4: Blocked answers while a handler holds the origin in a sync that hangs.
func TestBlockedDoesNotWaitForASync(t *testing.T) {
	w := newWorld(t)
	w.o.Away(uid(0xc0))
	w.o.mu.Lock()
	defer w.o.mu.Unlock()
	got := make(chan error, 1)
	go func() { got <- w.o.Blocked() }()
	select {
	case err := <-got:
		if !errors.Is(err, ErrAway) {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second): // for ever, if it waits: the test holds the lock
		t.Fatal("Blocked waits for the origin's lock")
	}
}

// F7: the newest of several published slots decides, whichever the map gives
// first; and the next session may come before the late end of the one before it.
func TestReturnChecksTheNewestOfSeveral(t *testing.T) {
	for range 20 {
		w := newWorld(t)
		w.complete(0xad, 1)
		older := *w.cut()
		w.complete(0xae, 2)
		w.o.Away(uid(0xc0))
		w.wantStays(&older)
	}
	w := newWorld(t)
	w.o.Away(uid(0xc0))
	for _, next := range []record.UUID{uid(0xc1), uid(0xc2)} {
		if err := w.o.Return(next, nil); err != nil {
			t.Fatal(err)
		}
		w.o.Away(uid(0xc0))
		if w.o.Blocked() != nil {
			t.Fatal("an old session's end gated the new one")
		}
		w.o.Away(next)
		if w.o.Blocked() == nil {
			t.Fatal("the end of the bound session did not gate")
		}
	}
}

// A barrier that lost its session has failed, and does not keep the origin away: A is
// asked to end it, whether its frame is durable here or not, and it goes with A's answer.
// One that is done or refused is asked for no more.
func TestReturnEndsBarriers(t *testing.T) {
	w := resumeWorld(t)
	synced, submitted, refused := uid(0xb1), uid(0xb2), uid(0xb3)
	w.syncedBarrier(synced)
	for _, op := range []record.UUID{submitted, refused} {
		if _, err := w.o.SubmitBarrier(ctx, op, FileSync); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.o.HandleBarrierDone(ctx, refused, nil, fsapi.Busy); err != nil {
		t.Fatal(err)
	}
	early := make(chan error, 1)
	go func() { _, err := w.o.WaitBarrier(ctx, synced); early <- err }()
	frames := len(w.source.frames)
	asked := map[record.UUID]bool{}
	for _, p := range w.back() {
		c, ok := p.(record.Cancel)
		if !ok {
			t.Fatalf("sent %T", p)
		}
		asked[c.Operation] = true
	}
	if len(asked) != 2 || !asked[synced] || !asked[submitted] || len(w.source.frames) != frames {
		t.Fatalf("asked for %v, %d new frames", asked, len(w.source.frames)-frames)
	}
	if err := <-early; !errors.Is(err, ErrBlocked) {
		t.Fatalf("the Sync that lost its session: %v", err)
	}
	for _, op := range []record.UUID{synced, submitted} { // the gate is lifted, and it failed all the same
		if st, err := w.o.WaitBarrier(ctx, op); st.State != BarrierBlocked || !errors.Is(err, ErrAway) {
			t.Fatalf("after the return: %+v %v", st, err)
		}
	}
	if err := w.cancelReply(0xb1, cancelUnknown, uid(0xc0)); err == nil {
		t.Fatal("an answer of the session before counted")
	}
	if err := errors.Join(w.cancelReply(0xb1, cancelUnknown, nextSession), w.cancelReply(0xb2, cancelWithdrawn, nextSession), w.cancelReply(0xb3, cancelUnknown, nextSession)); err != nil {
		t.Fatal(err)
	}
	for op, want := range map[record.UUID]bool{synced: false, submitted: false, refused: true} {
		if _, ok := w.o.BarrierStatus(op); ok != want {
			t.Fatalf("barrier %v is there: %t", op, ok)
		}
	}
}

// A barrier whose sync failed is no such case: what the stream holds is not known.
func TestReturnAfterAnUncertainBarrier(t *testing.T) {
	w := resumeWorld(t)
	w.complete(0xad, 1)
	op := uid(0xb1)
	if _, err := w.o.SubmitBarrier(ctx, op, FileSync); err != nil {
		t.Fatal(err)
	}
	w.source.fail = func(record.NormalRecord) bool { return true }
	if err := w.o.HandleBarrier(ctx, op, w.body(1, 3)); !errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	}
	w.o.Away(w.o.cfg.Session)
	if err := w.o.Return(nextSession, w.cut()); !errors.Is(err, ErrUncertain) || w.o.Blocked() == nil {
		t.Fatalf("returned: %v", err)
	}
}

// keepingPeer is a peer that keeps the frame of a lost barrier, if keeps.
type keepingPeer struct {
	*recordingPeer
	keeps bool
}

func (p keepingPeer) KeepsLostBarrier(record.Launch) bool { return p.keeps }

// The frame that stays in the stream goes right before its CANCEL, without a DURABLE, and only
// to a peer that keeps it. A barrier without a frame has only the CANCEL.
func TestALostBarrierSendsItsFrame(t *testing.T) {
	for _, keeps := range []bool{true, false} {
		w := resumeWorld(t)
		w.o.cfg.Peer = keepingPeer{w.peer, keeps}
		synced, submitted := uid(0xb1), uid(0xb2)
		w.syncedBarrier(synced)
		if _, err := w.o.SubmitBarrier(ctx, submitted, FileSync); err != nil {
			t.Fatal(err)
		}
		sent, frames := w.back(), 0
		for i, p := range sent {
			if _, ok := p.(record.Cancel); ok {
				continue
			}
			if _, ok := p.(record.NormalBarrier); !ok || i+1 == len(sent) || sent[i+1] != any(record.Cancel{Operation: synced}) {
				t.Fatalf("sent %v", names(sent...))
			}
			frames++
		}
		if want := map[bool]int{true: 1}[keeps]; frames != want || len(sent) != 2+want {
			t.Fatalf("keeps %t: sent %v", keeps, names(sent...))
		}
	}
}

// It goes before every operation in doubt: the DURABLE of one may cover it, and a node that is lost right behind that would leave a gap in M's copy.
func TestALostBarrierGoesBeforeTheOperations(t *testing.T) {
	w := resumeWorld(t)
	w.o.cfg.Peer = keepingPeer{w.peer, true}
	w.syncedBarrier(uid(0xb1))
	w.staged(0xae, 2)
	want := names(record.NormalBarrier{}, record.Cancel{}, record.OriginFragment{}, record.Durable{})
	if got := names(w.back()...); !slices.Equal(got, want) {
		t.Fatalf("sent %v, want %v", got, want)
	}
}
