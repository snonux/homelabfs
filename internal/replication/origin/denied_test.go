package origin

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// A denied request (docs/spec/Checkpoints-W3-daemon-wiring.md, "A denied request").

// denied submits op and lets A deny it with state and code.
func (w *world) denied(op, state uint8, code fsapi.Errno) {
	w.t.Helper()
	if _, err := w.o.Submit(ctx, w.request(op)); err != nil {
		w.t.Fatal(err)
	}
	w.answer(op, state, code, w.o.cfg.Session)
}

func (w *world) answer(op, state uint8, code fsapi.Errno, session record.UUID) {
	c := w.published(record.NormalRef{}, record.NormalRef{}, record.SelectedRef{})
	c.Header.Session, c.Payload = session, record.RequestReply{Operation: uid(op), State: state, Code: uint16(code)}
	w.o.Refused(c)
}

// wait is Wait, which must not take a second.
func (w *world) wait(op uint8) (Status, error) {
	within, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return w.o.Wait(within, uid(op))
}

// A denial is the end of a submission: a waiter gets it, the same claim again gets the same
// answer, and nothing more is sent for it.
func TestDenialIsFinal(t *testing.T) {
	for _, c := range []struct {
		state uint8
		code  fsapi.Errno
	}{{replyDenied, fsapi.Exists}, {replyDenied, fsapi.Stale}, {replyBusy, 0}, {replyUnsupported, 0}} {
		w := newWorld(t)
		w.denied(0xad, c.state, c.code)
		w.answer(0xad, replyDenied, fsapi.NoSpace, w.o.cfg.Session) // the first one stands
		sent := len(w.peer.sent)
		is := func(what string, st Status, err error) {
			t.Helper()
			if err != nil || st.Denied == nil || st.Denied.State != c.state || st.Denied.Code != uint16(c.code) || st.Grant != nil || st.Withdrawn {
				t.Errorf("state %d: %s: %+v, %v", c.state, what, st, err)
			}
		}
		st, err := w.wait(0xad)
		is("wait", st, err)
		st, err = w.o.Submit(ctx, w.request(0xad))
		is("the claim again", st, err)
		st, err = w.o.Cancel(ctx, uid(0xad))
		is("cancel", st, err)
		if left, err := w.o.Drain(ctx); left != 0 || err != nil {
			t.Errorf("drain: %d, %v", left, err)
		}
		if n := len(w.peer.sent); n != sent {
			t.Errorf("state %d: %d messages for a denied request", c.state, n-sent)
		}
	}
}

// What is no denial of this submission leaves it as it is, and its waiter waiting.
func TestNoDenial(t *testing.T) {
	for name, say := range map[string]func(w *world){
		"queued":            func(w *world) { w.answer(0xad, 1, 0, w.o.cfg.Session) },
		"an ID conflict":    func(w *world) { w.answer(0xad, 4, 0, w.o.cfg.Session) },
		"a retired ID":      func(w *world) { w.answer(0xad, 5, 0, w.o.cfg.Session) },
		"another session":   func(w *world) { w.answer(0xad, replyBusy, 0, nextSession) },
		"another operation": func(w *world) { w.answer(0xae, replyBusy, 0, w.o.cfg.Session) },
		"after the grant": func(w *world) {
			frame, _ := w.grant(0xad, 1, nil)
			if err := w.o.HandleGrant(ctx, frame); err != nil {
				w.t.Fatal(err)
			}
			w.answer(0xad, replyBusy, 0, w.o.cfg.Session)
		},
	} {
		w := newWorld(t)
		if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
			t.Fatal(err)
		}
		say(w)
		within, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		_, err := w.o.Wait(within, uid(0xad))
		cancel()
		if st, _ := w.o.Status(uid(0xad)); !errors.Is(err, context.DeadlineExceeded) || st.Denied != nil || w.o.open() != 1 {
			t.Errorf("%s: %+v, %v, %d in doubt", name, st, err, w.o.open())
		}
	}
}

// A denial that overtakes the answer to a CANCEL ends the wait too, and that answer changes
// nothing any more. The other way round the operation is withdrawn, as before.
func TestDenialBesideACancel(t *testing.T) {
	for _, first := range []bool{true, false} {
		w := newWorld(t)
		if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
			t.Fatal(err)
		}
		if _, err := w.o.Cancel(ctx, uid(0xad)); err != nil {
			t.Fatal(err)
		}
		if first {
			w.answer(0xad, replyBusy, 0, w.o.cfg.Session)
			if st, err := w.wait(0xad); err != nil || st.Denied == nil {
				t.Errorf("%+v, %v", st, err)
			}
		}
		if err := w.cancelReply(0xad, cancelUnknown, w.o.cfg.Session); err != nil {
			t.Fatal(err)
		}
		w.answer(0xad, replyBusy, 0, w.o.cfg.Session)
		if st, err := w.wait(0xad); err != nil || st.Denied == nil == first || st.Withdrawn == first || w.o.open() != 0 {
			t.Errorf("denied first %v: %+v, %v", first, st, err)
		}
	}
}

// On a real stream that has room for a few open operations, any number of denied ones fits,
// and a lost denial gives its room back with the next session.
func TestDeniedRequestsKeepNoRoom(t *testing.T) {
	w, src := roomWorld(t, 0)
	if err := src.ReserveRelease(ctx, nil); err != nil {
		t.Fatal(err)
	}
	room := byte(0)
	for ; room < 100; room++ {
		if _, err := w.o.Submit(ctx, w.request(room+1)); errors.Is(err, ErrFull) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if room == 0 || room == 100 {
		t.Fatalf("room for %d", room)
	}
	for op := byte(1); op <= room; op++ {
		w.answer(op, replyBusy, 0, w.o.cfg.Session)
	}
	for op := byte(100); op < 200; op++ {
		w.denied(op, replyBusy, 0)
	}
	if n := src.Reserve().Open; n != 0 {
		t.Errorf("%d denied operations keep room", n)
	}
	w.o.cfg.Resume = true
	if _, err := w.o.Submit(ctx, w.request(0xf0)); err != nil {
		t.Fatal(err)
	}
	w.o.Away(w.o.cfg.Session) // and with it the denial
	if err := errors.Join(w.o.Return(nextSession, nil), w.o.Resume(ctx), w.cancelReply(0xf0, cancelUnknown, nextSession)); err != nil {
		t.Fatal(err)
	}
	if st, err := w.wait(0xf0); err != nil || !st.Withdrawn || st.Denied != nil || src.Reserve().Open != 0 {
		t.Errorf("a lost denial: %+v, %v, %d open", st, err, src.Reserve().Open)
	}
}
