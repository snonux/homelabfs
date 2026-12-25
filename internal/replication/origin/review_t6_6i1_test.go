package origin

// Review of T6 slice 6i-1 (18fb7058): C47 in the origin. See REVIEW-ad5-t6-4.md, part 15.

import (
	"errors"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Two origins live through the same random events, one with a right that is stopped somewhere, and
// one without. The stopped one writes a DECLINE only where the other does, writes it whenever nothing
// but the stop is in the way, and writes nothing after the first other reason that it noted beside the stop.
func TestReviewT66i1AStoppedOriginBesideOneThatIsNot(t *testing.T) {
	wrote, barred, lifted := 0, 0, 0
	for seed := range uint64(500) {
		rng := rand.New(rand.NewPCG(seed, 610))
		var both [2]*world
		for i := range both {
			both[i] = newWorld(t)
			both[i].o.cfg.Resume = seed%2 == 0
			w := both[i]
			w.staged(0xa1, 1)
			w.previous = &record.SelectedRef{Slot: w.slot(1), Certificate: record.NormalRef{Stream: w.aStream, Sequence: 99, Creator: w.authority.Sequencer, Kind: record.NormalSelectionKind}}
			w.staged(0xa2, 2)
		}
		right := both[0].rightOf(&floor{})
		both[0].o.cfg.Right = right
		stopped, bar, session, next := false, false, byte(0xc0), byte(0xc1)
		for range 12 {
			var do func(w *world) error
			other, fails := false, false
			switch rng.IntN(9) {
			case 0:
				if !stopped {
					stopped = true
					right.Stop()
					if rng.IntN(2) == 0 { // somebody hears of it
						_, _ = both[0].o.Submit(ctx, both[0].request(0xaf))
					}
				}
				continue
			case 1:
				other = true
				do = func(w *world) error { w.o.Away(uid(session)); return nil }
			case 2:
				do = func(w *world) error { w.o.Away(uid(0xee)); return nil } // another session
			case 3:
				to := next
				do = func(w *world) error { return w.o.Return(uid(to), w.cut()) }
			case 4:
				if rng.IntN(3) > 0 {
					continue
				}
				other = true
				do = func(w *world) error { w.o.Revoke(errors.New("released")); return nil }
			case 5, 6:
				op := []byte{0xa1, 0xa2}[rng.IntN(2)]
				fails = rng.IntN(5) == 0
				do = func(w *world) error { _, err := w.o.Cancel(ctx, uid(op)); return err }
			case 7:
				do = func(w *world) error { _, err := w.o.Drain(ctx); return err }
			default:
				do = func(w *world) error { return w.o.Resume(ctx) }
			}
			var n [2]int
			var errs [2]error
			tried := false
			for i, w := range both {
				was := len(w.source.frames)
				w.source.fail = func(record.NormalRecord) bool { tried = tried || fails && i == 0; return fails }
				errs[i] = do(w)
				w.source.fail = nil
				n[i] = len(w.source.frames) - was
			}
			if both[1].o.cfg.Session == uid(next) {
				if back := both[0].o.cfg.Session == uid(next); back { // stopped: finding 73
					bar = false
				} else if !stopped {
					t.Fatalf("seed %d: %v, %v", seed, errs[0], errs[1])
				} else { // the other may go on, and is no measure any more
					lifted++
					break
				}
				session, next = next, next+1
			}
			if stopped && bar && n[0] != 0 {
				t.Fatalf("seed %d: %d frames behind another reason", seed, n[0])
			}
			if n[0] > n[1] {
				t.Fatalf("seed %d: the stopped one wrote %d, the other %d", seed, n[0], n[1])
			}
			if !bar && n[0] != n[1] {
				t.Fatalf("seed %d: the stopped one wrote %d, the other %d: %v, %v", seed, n[0], n[1], errs[0], errs[1])
			}
			if stopped {
				wrote += n[0]
				if bar && n[1] > 0 || bar && errors.Is(errs[0], ErrBlocked) {
					barred++
				}
			}
			bar = bar || other || tried
		}
	}
	if t.Logf("behind a stop %d DECLINEs, %d refused, %d sessions that came back at the other", wrote, barred, lifted); wrote < 100 || barred < 100 || lifted < 5 {
		t.Fatal("too few")
	}
}

// Finding 73: a session that ends and comes back before the origin heard of its stop lifts the bar.
// Part 14 says that nothing does. Only with Config.Resume, which each origin with clients has.
func TestReviewT66i1ShowsAReturnUnderAStoppedRight(t *testing.T) {
	for _, heard := range []bool{true, false} {
		w := newWorld(t)
		w.o.cfg.Resume = true
		right := w.rightOf(&floor{})
		w.o.cfg.Right = right
		w.staged(0xad, 1)
		right.Stop()
		if err := right.Drain(ctx); err != nil {
			t.Fatal(err)
		}
		if heard {
			_, _ = w.o.Submit(ctx, w.request(0xae))
		}
		w.o.Away(uid(0xc0))
		back := w.o.Return(uid(0xc1), w.cut())
		_, err := w.o.Cancel(ctx, uid(0xad))
		st, _ := w.o.Status(uid(0xad))
		if heard && (back == nil || !errors.Is(err, ErrAway) || st.State != Staged) {
			t.Fatalf("the stop was heard: %v, %v, %v", back, err, st.State)
		}
		if !heard && (back != nil || err != nil || st.State != Declined) {
			t.Fatalf("finding 73 is closed: %v, %v, %v; turn this test round", back, err, st.State)
		}
		if _, err := w.o.Submit(ctx, w.request(0xaf)); !errors.Is(err, ErrStopped) { // it chooses nothing all the same
			t.Fatal(err)
		}
	}
}
