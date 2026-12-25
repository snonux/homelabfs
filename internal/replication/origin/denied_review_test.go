package origin

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Independent review of hb5-denials. See REVIEW-hb5-denials.md.

// reviewA is what A holds of one operation, and what is on its way from A to the origin.
type reviewA struct {
	has, granted, denied bool // A holds the request, issued a grant, said a final no
	frame                []byte
}

// A model of A, new (BUSY) or old (it ends the session), against the origin. REQUEST, denial,
// grant, CANCEL and its answer travel in order on one connection, as they do in the daemon, and
// the session ends anywhere, with what is on the way. Whatever happens:
//
//   - a denied operation never has a frame of this origin, and a granted one is never denied;
//   - no waiter hangs once everything arrived on a session that lives;
//   - the room announced is that of the operations whose grant may still come.
func TestReviewDenialModel(t *testing.T) {
	var denied, withdrawn, declined, lost, old int
	for seed := range uint64(400) {
		rng := rand.New(rand.NewPCG(seed, 41))
		w := resumeWorld(t)
		oldA := seed%4 == 0
		as := map[byte]*reviewA{}
		session, serial := w.o.cfg.Session, uint64(0)
		open := byte(0) // the operation that has A's slot
		var way []func() error
		ends := func() {
			w.o.Away(session)
			way, lost = nil, lost+1
			for _, a := range as { // A forgets what waits with the session
				a.has = a.granted
			}
			session = uid(byte(1 + rng.IntN(250)))
			if err := w.o.Return(session, w.cut()); err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
		}
		// told reads what the origin sent since the last look, as A does.
		seen := 0
		told := func() {
			for ; seen < len(w.peer.sent); seen++ {
				m := w.peer.sent[seen].control
				if m == nil || m.Header.Session != session {
					continue
				}
				switch q := m.Payload.(type) {
				case record.Request:
					op := q.Operation[0]
					if as[op] == nil {
						as[op] = &reviewA{has: true}
					}
				case record.Cancel:
					op, a := q.Operation[0], as[q.Operation[0]]
					state := uint8(cancelUnknown)
					if a != nil && a.granted {
						frame := a.frame
						way = append(way, func() error { return w.o.HandleGrant(ctx, frame) })
						continue
					} else if a != nil && a.has {
						state, a.has = cancelWithdrawn, false
					}
					s := session
					way = append(way, func() error { return w.cancelReply(op, state, s) })
				}
			}
		}
		next := byte(0)
		for range 60 {
			switch rng.IntN(9) {
			case 0, 1:
				if next < 40 {
					next++
					if _, err := w.o.Submit(ctx, w.request(next)); err != nil {
						t.Fatalf("seed %d: %v", seed, err)
					}
				}
			case 2, 3: // A decides about something that it has and did not grant
				told()
				for op := byte(1); op <= next; op++ {
					a := as[op]
					if a == nil || !a.has || a.granted {
						continue
					}
					if oldA {
						old++
						ends()
					} else {
						a.has, a.denied, denied = false, true, denied+1
						state, s := []uint8{replyDenied, replyBusy, replyUnsupported}[rng.IntN(3)], session
						way = append(way, func() error { w.answer(op, state, 0, s); return nil })
					}
					break
				}
			case 4:
				told()
				for op := byte(1); op <= next; op++ {
					a := as[op]
					if open != 0 || a == nil || !a.has || a.granted {
						continue
					}
					serial++
					frame, _ := w.grant(op, serial, nil)
					a.granted, a.frame, open = true, frame, op
					way = append(way, func() error { return w.o.HandleGrant(ctx, frame) })
					break
				}
			case 5:
				if next > 0 {
					_, _ = w.o.Cancel(ctx, uid(1+byte(rng.IntN(int(next)))))
				}
			case 6, 7:
				told()
				if len(way) > 0 {
					arrive := way[0]
					way = way[1:]
					if err := arrive(); err != nil {
						t.Fatalf("seed %d: %v", seed, err)
					}
				}
			case 8:
				if rng.IntN(4) == 0 {
					ends()
					if err := w.o.Resume(ctx); err != nil {
						t.Fatalf("seed %d: %v", seed, err)
					}
				}
			}
			expected := 0
			for op, a := range as {
				st, known := w.o.Status(uid(op))
				if !known || st.Denied != nil && (a.granted || st.Grant != nil || !a.denied) {
					t.Fatalf("seed %d: operation %d: A %+v, origin %+v", seed, op, a, st)
				}
			}
			for _, op := range w.o.ops {
				if op.room {
					expected++
				}
				if op.refused && (op.room || op.grantFrame != nil || len(op.own) != 0) {
					t.Fatalf("seed %d: a denied operation keeps %+v", seed, op.status())
				}
			}
			if w.o.expected != expected {
				t.Fatalf("seed %d: room for %d announced, %d expected", seed, w.o.expected, expected)
			}
		}
		// All that is on the way arrives, and one more session settles the rest.
		ends()
		if err := w.o.Resume(ctx); err != nil {
			t.Fatal(err)
		}
		for told(); len(way) > 0; told() {
			arrive := way[0]
			way = way[1:]
			if err := arrive(); err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
		}
		for op := byte(1); op <= next; op++ {
			st, _ := w.o.Status(uid(op))
			switch {
			case st.Grant != nil:
				if st.State == Declined {
					declined++
				}
				if as[op] == nil || !as[op].granted {
					t.Fatalf("seed %d: operation %d has a grant that A never gave", seed, op)
				}
				continue
			case st.Withdrawn:
				withdrawn++
			case st.Denied == nil:
				t.Fatalf("seed %d: operation %d is still in doubt: %+v", seed, op, st)
			}
			if _, err := w.wait(op); err != nil {
				t.Fatalf("seed %d: the wait for %d: %v", seed, op, err)
			}
		}
	}
	t.Logf("%d denied, %d withdrawn, %d declined, %d sessions lost, %d by an old A", denied, withdrawn, declined, lost, old)
	if denied < 100 || withdrawn < 100 || declined < 20 || old < 20 {
		t.Error("the model did not reach what it is for")
	}
}

// Denial and grant of one operation at the same moment, which no A that keeps the protocol
// sends: the origin takes one of them, never both, and a denied one leaves no frame. The
// waiter hears of the one that was taken.
func TestReviewDenialRacesGrant(t *testing.T) {
	var taken [2]int
	for n := range 300 {
		w := newWorld(t)
		if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
			t.Fatal(err)
		}
		frame, _ := w.grant(0xad, 1, nil)
		start, granted := make(chan struct{}), make(chan error, 1)
		said := make(chan struct{})
		go func() { <-start; granted <- w.o.HandleGrant(ctx, frame) }()
		go func() {
			<-start
			time.Sleep(time.Duration(n) * 10 * time.Microsecond) // the grant is decoded first
			w.answer(0xad, replyBusy, 0, w.o.cfg.Session)
			close(said)
		}()
		close(start)
		err := <-granted
		<-said
		st, _ := w.o.Status(uid(0xad))
		if (st.Denied != nil) != (err != nil) || (st.Grant != nil) != (err == nil) || err != nil && len(w.source.kinds(t)) != 0 {
			t.Fatalf("%+v, %v, frames %v", st, err, w.source.kinds(t))
		}
		if err == nil {
			taken[0]++
		} else {
			taken[1]++
		}
	}
	t.Logf("%d granted, %d denied", taken[0], taken[1])
	if taken[0] == 0 {
		t.Error("the grant never came first")
	}
}

// What becomes of a grant that comes for an operation that can have none any more. A withdrawn
// one still ends the slot, by a DECLINE. A denied one cannot: neither while the origin has it,
// nor once its caller has the answer, nor on the next session. No frame is made for it, so
// nothing of the write happens, but A's slot has nobody who ends it.
func TestReviewGrantAfterDenial(t *testing.T) {
	for _, c := range []struct {
		name  string
		say   func(w *world)
		taken bool
	}{
		{"withdrawn", func(w *world) {
			if _, err := w.o.Cancel(ctx, uid(0xad)); err != nil {
				w.t.Fatal(err)
			}
			if err := w.cancelReply(0xad, cancelUnknown, w.o.cfg.Session); err != nil {
				w.t.Fatal(err)
			}
		}, true},
		{"denied", func(w *world) { w.answer(0xad, replyDenied, 5, w.o.cfg.Session) }, false},
		{"denied and forgotten", func(w *world) {
			w.answer(0xad, replyDenied, 5, w.o.cfg.Session)
			w.o.Forget(uid(0xad))
		}, false},
		{"withdrawn, then denied", func(w *world) {
			if _, err := w.o.Cancel(ctx, uid(0xad)); err != nil {
				w.t.Fatal(err)
			}
			if err := w.cancelReply(0xad, cancelUnknown, w.o.cfg.Session); err != nil {
				w.t.Fatal(err)
			}
			w.answer(0xad, replyBusy, 0, w.o.cfg.Session)
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := resumeWorld(t)
			if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
				t.Fatal(err)
			}
			c.say(w)
			frame, _ := w.grant(0xad, 1, nil)
			err := w.o.HandleGrant(ctx, frame)
			kinds := w.source.kinds(t)
			if (err == nil) != c.taken || c.taken != slices.Contains(names(kinds...), "record.OriginChoice") || !c.taken && len(kinds) != 0 {
				t.Fatalf("%v, frames %v", err, kinds)
			}
			if c.taken {
				return
			}
			if sent := w.back(); len(sent) != 0 {
				t.Errorf("the next session sends %v", names(sent...))
			}
			if err := w.o.HandleGrant(ctx, frame); err == nil {
				t.Error("the same grant is taken on the next session")
			}
		})
	}
}

// Many waiters, two denials and a drain at once: every waiter gets the one denial that stands.
func TestReviewDenialWakesEveryone(t *testing.T) {
	for n := range 50 {
		w := newWorld(t)
		if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
			t.Fatal(err)
		}
		got := make(chan string, 8)
		for range cap(got) {
			go func() {
				within, cancel := context.WithTimeout(ctx, time.Minute) // against a hang only
				defer cancel()
				st, err := w.o.Wait(within, uid(0xad))
				if err != nil || st.Denied == nil {
					got <- fmt.Sprint(st, err)
					return
				}
				got <- fmt.Sprint(st.Denied.State)
			}()
		}
		done := make(chan struct{}, 3)
		go func() { w.answer(0xad, replyBusy, 0, w.o.cfg.Session); done <- struct{}{} }()
		go func() { w.answer(0xad, replyDenied, 5, w.o.cfg.Session); done <- struct{}{} }()
		go func() { _ = w.o.Blocked(); _ = w.o.Unresolved(); done <- struct{}{} }()
		for range cap(done) {
			<-done
		}
		first := <-got
		for range cap(got) - 1 {
			if next := <-got; next != first {
				t.Fatalf("round %d: %q and %q", n, first, next)
			}
		}
		if first != fmt.Sprint(replyBusy) && first != fmt.Sprint(replyDenied) {
			t.Fatal(first)
		}
	}
}
