package origin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// floor is a promise store that closes nothing until it says so.
type floor struct{ closed error }

func (f *floor) Closed(record.NormalAuthority) error { return f.closed }
func (f *floor) Promise(context.Context, record.NormalAuthority, record.TransitionPromise, promise.GrantReader) (promise.Result, error) {
	return promise.Result{}, errors.New("nobody promises here")
}

// rightOf is the real right of w's origin.
func (w *world) rightOf(f *floor) *fence.Participant {
	w.t.Helper()
	p, err := fence.NewParticipant(fence.ParticipantConfig{Predecessor: w.authority, Store: f,
		Domain: fence.Domain{Key: fence.Key{Kind: fence.OriginChoice, Launch: w.launch, Predecessor: w.hash}}})
	if err != nil {
		w.t.Fatal(err)
	}
	return p
}

var ended = func() context.Context {
	c, cancel := context.WithCancel(context.Background())
	cancel()
	return c
}()

// taken tells whether somebody has the right now.
func taken(p *fence.Participant) bool { return p.Drain(ended) != nil }

// openRight checks that the right is asked once for each step, under the origin's lock and
// under no lock of the stream.
type openRight struct {
	*fence.Participant
	r     *traced
	asked int
}

func (p *openRight) Admit() (func(), error) {
	if p.r.o.mu.TryLock() {
		p.r.t.Error("asked without the origin's lock")
	}
	if s := p.r.o.cfg.Shared; s != nil {
		s.Next() // it takes the lock of the stream
	}
	if taken(p.Participant) {
		p.r.t.Error("asked twice for one step")
	}
	p.asked++
	done, err := p.Participant.Admit()
	return func() {
		if done(); p.r.o.mu.TryLock() {
			p.r.t.Error("given back without the origin's lock")
		}
	}, err
}

// With a right that nobody stopped, every byte, call, order, lock and answer is as without one,
// which TestAnOriginWithoutARightIsAsBefore compares with the origin before slice 6e.
func TestAnOpenRightChangesNothing(t *testing.T) {
	for owner, want := range map[bool]string{false: beforeRights, true: beforeRightsOwner} {
		var p *openRight
		r := newTraced(t, owner, func(r *traced, c *Config) {
			p = &openRight{Participant: r.rightOf(&floor{}), r: r}
			c.Right = p
		})
		r.life()
		if got := r.sum(); got != want || p.asked < 30 || taken(p.Participant) {
			t.Errorf("owner %v: %s, want %s, asked %d:\n%s", owner, got, want, p.asked, strings.Join(r.lines, "\n"))
		}
	}
}

// declines tells of a frame of the origin whether it is a DECLINE.
func declines(t *testing.T, frame []byte) bool {
	t.Helper()
	n, err := record.DecodeNormal(frame)
	if err != nil {
		t.Fatal(err)
	}
	c, ok := n.Payload.(record.OriginChoice)
	return ok && c.Choice == choiceDecline
}

// The right is stopped before each line of the trace, so at every point of every step. The step
// that has it ends, and Drain waits for that. After it no frame is written but a DECLINE, nothing
// is sent but that and a CANCEL, nothing more is done, and nobody waits.
func TestAStopAtEveryPoint(t *testing.T) {
	for _, owner := range []bool{false, true} {
		seen := map[string]int{}
		for at := 1; ; at++ {
			var right *fence.Participant
			r := newTraced(t, owner, func(r *traced, c *Config) { right = r.rightOf(&floor{}); c.Right = right })
			line, stopped, held, over := 0, false, false, false
			var frames, sends int
			var done []record.UUID
			r.each = func(inside bool) {
				if line++; stopped && !over && !inside { // the step in which it was stopped has ended
					over = true
					if frames, sends = len(r.source.frames), len(r.peer.sent); taken(right) {
						t.Fatalf("line %d: a step ended and keeps the right", at)
					}
					done = r.replied()
				}
				if line == at {
					right.Stop()
					if stopped, held = true, taken(right); held && !inside {
						t.Fatalf("line %d: taken between two steps", at)
					}
					if over = !inside; over {
						frames, sends, done = len(r.source.frames), len(r.peer.sent), r.replied()
					}
					if inside && !held { // only a step that declines, or cancels, goes without
						frames, sends, done, over = len(r.source.frames), len(r.peer.sent), r.replied(), true
						seen["without"]++
					}
				}
			}
			r.last = func() { r.nobodyWaits(at) }
			r.life()
			if !stopped {
				t.Logf("owner %v: %d points, %v", owner, at-1, seen)
				if at < 100 || seen["held"] < 30 || seen["declined"] == 0 || seen["without"] == 0 || seen["sent"] == 0 {
					t.Fatal("hardly anything was looked at")
				}
				break
			}
			if held {
				seen["held"]++
			}
			for _, f := range r.source.frames[frames:] {
				if !declines(t, f) {
					t.Fatalf("line %d: a frame after the stop:\n%s", at, strings.Join(r.lines, "\n"))
				}
				seen["declined"]++
			}
			ours := map[uint64]bool{} // the declines, for their DURABLE
			for _, f := range r.source.frames {
				if ref, err := record.NormalReference(f); err == nil && declines(t, f) {
					ours[ref.Sequence] = true
				}
			}
			for _, s := range r.peer.sent[sends:] {
				seen["sent"]++
				if s.control == nil {
					if !declines(t, s.frame) {
						t.Fatalf("line %d: a frame was sent after the stop", at)
					}
					continue
				}
				switch p := s.control.Payload.(type) {
				case record.Cancel:
				case record.Durable:
					if !ours[p.Through] {
						t.Fatalf("line %d: a DURABLE after the stop", at)
					}
				default:
					t.Fatalf("line %d: %T was sent after the stop", at, p)
				}
			}
			if len(r.peer.barriers) > 0 && !strings.Contains(strings.Join(r.lines, "\n"), "-> barrier {State") {
				t.Fatalf("line %d: a barrier was asked for after the stop", at)
			}
			if got := r.lastDone; !slices.Equal(got, done) {
				t.Fatalf("line %d: done were %v, and then %v", at, done, got)
			}
			if err := r.o.Blocked(); !errors.Is(err, ErrStopped) || !errors.Is(err, ErrBlocked) {
				t.Fatalf("line %d: %v", at, err)
			}
			if taken(right) {
				t.Fatalf("line %d: the right was not given back", at)
			}
		}
	}
}

var everyOp = []byte{0xa1, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7}

func (r *traced) replied() (out []record.UUID) {
	if r.lastDone != nil {
		return r.lastDone // forgotten by now
	}
	for id, op := range r.o.ops { // the origin may be locked by the step that this is called in
		if op.state == Replied {
			out = append(out, id)
		}
	}
	slices.SortFunc(out, func(a, b record.UUID) int { return int(a[0]) - int(b[0]) })
	return out
}

// nobodyWaits asks for every operation as a caller does that has all the time in the world.
func (r *traced) nobodyWaits(at int) {
	r.lastDone = r.replied()
	if r.o.Blocked() == nil { // no stop in this life
		return
	}
	for _, b := range everyOp {
		st, err := within(r.t, func() (Status, error) { return r.o.Wait(ctx, uid(b)) })
		out, told := r.o.Outcome(uid(b))
		switch {
		case errors.Is(err, ErrUnknown): // it was never admitted
		case told != (st.State == Replied) || told && (err != nil || out.Cut.Slot.Serial == 0):
			r.t.Fatalf("line %d, %x: %+v, %v, and told %v", at, b, st, err, told)
		case !told && err == nil && !st.Withdrawn && st.Denied == nil:
			r.t.Fatalf("line %d, %x: %+v without an error", at, b, st)
		case err != nil && !errors.Is(err, ErrStopped):
			r.t.Fatalf("line %d, %x: %v", at, b, err)
		}
	}
	st, err := within(r.t, func() (BarrierStatus, error) { return r.o.WaitBarrier(ctx, uid(0xb1)) })
	if (st.State == BarrierDone) != (err == nil) || err != nil && !errors.Is(err, ErrStopped) && !errors.Is(err, ErrUnknown) {
		r.t.Fatalf("line %d: barrier %+v, %v", at, st, err)
	}
}

func within[T any](t testing.TB, f func() (T, error)) (out T, err error) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); out, err = f() }()
	select {
	case <-done:
		return out, err
	case <-time.After(10 * time.Second):
		t.Fatal("somebody waits for ever")
		panic("unreachable")
	}
}

// Whoever waits is woken by the stop alone, in each state, and hears no success. What the origin
// had written stays, a new write is refused before it is sent, and no new session opens the origin.
func TestAStopWakesWhoeverWaits(t *testing.T) {
	for _, state := range []State{Submitted, Cancelled, Staged, Committed, Resulted} {
		t.Run(fmt.Sprint(state), func(t *testing.T) {
			w := newWorld(t)
			right := w.rightOf(&floor{})
			w.o.cfg.Right, w.o.cfg.Resume = right, true
			w.reach(state)
			if st, _ := w.o.Status(uid(0xad)); st.State != state {
				t.Fatalf("%+v", st)
			}
			if _, err := w.o.SubmitBarrier(ctx, uid(0xb1), FileSync); err != nil {
				t.Fatal(err)
			}
			type heard struct {
				state any
				err   error
			}
			waits := make(chan heard, 20)
			for i := range 20 {
				go func() {
					if i%2 == 0 {
						st, err := w.o.Wait(ctx, uid(0xad))
						waits <- heard{st.State, err}
						return
					}
					st, err := w.o.WaitBarrier(ctx, uid(0xb1))
					waits <- heard{st.State, err}
				}()
			}
			time.Sleep(5 * time.Millisecond)
			sent, frames := w.peer.count(), len(w.source.frames)
			right.Stop()
			if err := w.o.Blocked(); !errors.Is(err, ErrStopped) {
				t.Fatalf("the status does not say it at once: %v", err)
			}
			for range 20 {
				h, _ := within(t, func() (heard, error) { return <-waits, nil })
				if !errors.Is(h.err, ErrStopped) || !errors.Is(h.err, ErrBlocked) || h.state != state && h.state != BarrierBlocked {
					t.Fatalf("%+v", h)
				}
			}
			if _, told := w.o.Outcome(uid(0xad)); told {
				t.Fatal("told as done")
			}
			if _, err := w.o.Submit(ctx, w.request(0xae)); !errors.Is(err, ErrStopped) {
				t.Fatal(err)
			}
			if _, known := w.o.Status(uid(0xae)); known || w.peer.count() != sent || len(w.source.frames) != frames {
				t.Fatal("something was sent, written or admitted")
			}
			w.o.Away(uid(0xc0))
			if err := w.o.Return(uid(0xc1), nil); !errors.Is(err, ErrStopped) || w.o.Resume(ctx) != nil || w.peer.count() != sent {
				t.Fatalf("a new session: %v", err)
			}
			w.o.Revoke(errors.New("released"))
			if !errors.Is(w.o.Blocked(), ErrStopped) {
				t.Fatal("another reason took its place")
			}
		})
	}
}

// A barrier's caller is woken though nobody waits for a write.
func TestAStopWakesABarrierAlone(t *testing.T) {
	w := newWorld(t)
	right := w.rightOf(&floor{})
	w.o.cfg.Right = right
	if _, err := w.o.SubmitBarrier(ctx, uid(0xb1), FileSync); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(5*time.Millisecond, right.Stop)
	st, err := within(t, func() (BarrierStatus, error) { return w.o.WaitBarrier(ctx, uid(0xb1)) })
	if st.State != BarrierBlocked || !errors.Is(err, ErrStopped) {
		t.Fatalf("%+v, %v", st, err)
	}
}

// An operation that is forgotten before its waiter looks again is told as before: nothing.
func TestAWaitOverAForgottenOperation(t *testing.T) {
	w := newWorld(t)
	w.reach(Submitted)
	type heard struct {
		st  Status
		err error
	}
	waits := make(chan heard, 1)
	go func() { st, err := w.o.Wait(ctx, uid(0xad)); waits <- heard{st, err} }()
	time.Sleep(10 * time.Millisecond) // it waits by now; if not, it does not know the operation
	w.o.mu.Lock()
	w.o.ops[uid(0xad)].finish()
	time.Sleep(10 * time.Millisecond)
	delete(w.o.ops, uid(0xad))
	w.o.mu.Unlock()
	if h, _ := within(t, func() (heard, error) { return <-waits, nil }); h.st.State != 0 || h.err != nil && !errors.Is(h.err, ErrUnknown) {
		t.Fatalf("%+v", h)
	}
}

// reach brings 0xad to state.
func (w *world) reach(state State) {
	w.t.Helper()
	must := func(err error) {
		if w.t.Helper(); err != nil {
			w.t.Fatal(err)
		}
	}
	switch state {
	case Submitted, Cancelled:
		must(second(w.o.Submit(ctx, w.request(0xad))))
		if state == Cancelled {
			must(second(w.o.Cancel(ctx, uid(0xad))))
		}
	case Staged:
		w.staged(0xad, 1)
	case Committed:
		w.commit()
	case Resulted:
		w.resulted()
	}
}

// A stopped origin still declines, which only rules a COMMIT out: when its caller cancels and when
// its node stops. Drain of the right does not wait for it.
func TestAStoppedOriginDeclines(t *testing.T) {
	for name, end := range map[string]func(*Origin) error{
		"cancel": func(o *Origin) error { return second(o.Cancel(ctx, uid(0xad))) },
		"drain": func(o *Origin) error {
			if _, err := o.Drain(ctx); !errors.Is(err, ErrStopped) {
				return fmt.Errorf("drain: %w", err)
			}
			return nil
		},
	} {
		w := newWorld(t)
		right := w.rightOf(&floor{})
		w.o.cfg.Right = right
		w.staged(0xad, 1)
		right.Stop()
		if _, err := w.o.Submit(ctx, w.request(0xae)); !errors.Is(err, ErrStopped) { // the origin knows
			t.Fatal(err)
		}
		if err := end(w.o); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if st, _ := w.o.Status(uid(0xad)); st.State != Declined || !declines(t, w.source.frames[len(w.source.frames)-1]) {
			t.Fatalf("%s: %+v", name, st)
		}
	}
	// Not one that is gated for another reason besides.
	w := newWorld(t)
	right := w.rightOf(&floor{})
	w.o.cfg.Right = right
	w.staged(0xad, 1)
	w.o.Revoke(errors.New("released"))
	right.Stop()
	if _, err := w.o.Cancel(ctx, uid(0xad)); !errors.Is(err, ErrBlocked) || len(w.source.frames) != 1 {
		t.Fatalf("a revoked origin: %v", err)
	}
}

// A withdrawal that A confirms after the stop is still known to have no effect.
func TestAWithdrawalAfterTheStop(t *testing.T) {
	w := newWorld(t)
	right := w.rightOf(&floor{})
	w.o.cfg.Right = right
	w.reach(Cancelled)
	right.Stop()
	_, _ = w.o.Submit(ctx, w.request(0xae))
	if err := w.cancelReply(0xad, 1, uid(0xc0)); err != nil {
		t.Fatal(err)
	}
	if st, err := w.o.Wait(ctx, uid(0xad)); err != nil || !st.Withdrawn {
		t.Fatalf("%+v, %v", st, err)
	}
}

// A floor that closes the authority stops the origin at its next message, and wakes whoever waits,
// though nobody stopped the right.
func TestAFloorThatClosesStopsTheOrigin(t *testing.T) {
	w, f := newWorld(t), &floor{}
	w.o.cfg.Right = w.rightOf(f)
	grant, _ := w.staged(0xad, 1)
	waits := make(chan error, 1)
	go func() { _, err := w.o.Wait(ctx, uid(0xad)); waits <- err }()
	f.closed = promise.ErrClosed
	prepared, _ := w.accept(0xad, 1, grant, 1, grant, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); !errors.Is(err, promise.ErrClosed) || !errors.Is(err, ErrStopped) || len(w.source.frames) != 1 {
		t.Fatal(err)
	}
	if err, _ := within(t, func() (error, error) { return <-waits, nil }); !errors.Is(err, ErrStopped) {
		t.Fatal(err)
	}
	f.closed = nil // it stays stopped
	if err := w.o.HandleAcceptance(ctx, prepared); !errors.Is(err, ErrStopped) {
		t.Fatal(err)
	}
}

// A COMMIT whose sync runs while the right is stopped counts: Drain waits for it, and so does the
// caller, who hears that the write is in doubt. One whose sync fails then stays uncertain.
func TestAStopWhileTheCommitIsSynced(t *testing.T) {
	for _, fails := range []bool{false, true} {
		w := newWorld(t)
		right := w.rightOf(&floor{})
		w.o.cfg.Right = right
		grant, _ := w.staged(0xad, 1)
		syncing, end := make(chan struct{}), make(chan struct{})
		w.source.fail = func(record.NormalRecord) bool { close(syncing); <-end; return fails }
		handled, waited, drained := make(chan error, 1), make(chan error, 1), make(chan error, 1)
		prepared, _ := w.accept(0xad, 1, grant, 1, grant, 0)
		go func() { handled <- w.o.HandleAcceptance(ctx, prepared) }()
		<-syncing
		go func() { _, err := w.o.Wait(ctx, uid(0xad)); waited <- err }()
		right.Stop()
		go func() { drained <- right.Drain(ctx) }()
		select {
		case err := <-drained:
			t.Fatalf("drained while a COMMIT is synced: %v", err)
		case err := <-waited:
			t.Fatalf("told while a COMMIT is synced: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
		close(end)
		if err := <-handled; (err != nil) != fails {
			t.Fatal(err)
		}
		if err := <-drained; err != nil {
			t.Fatal(err)
		}
		want, state := ErrStopped, Committed
		if fails {
			want, state = ErrUncertain, Uncertain
		}
		if err := <-waited; !errors.Is(err, want) {
			t.Fatalf("fails %v: %v", fails, err)
		}
		if st, _ := w.o.Status(uid(0xad)); st.State != state {
			t.Fatalf("%+v", st)
		}
	}
}

// Whoever does not take the right first writes nothing and says nothing, also without a Right.
func TestNoFrameWithoutTheRight(t *testing.T) {
	w := newWorld(t)
	grant, _ := w.staged(0xad, 1)
	op := w.o.ops[uid(0xad)]
	if err := w.o.choose(ctx, op, choiceCommit, &grant); !errors.Is(err, ErrRefused) || op.state != Staged {
		t.Fatalf("a COMMIT: %v", err)
	}
	for _, payload := range []any{record.OriginChoice{Choice: choiceCommit}, record.OriginFragment{}, record.NormalResult{}, record.NormalBarrier{}} {
		if _, _, refusal, err := w.o.place(ctx, uid(0xad), payload, nil); !errors.Is(refusal, ErrRefused) || !strings.Contains(refusal.Error(), "without the right") || err != nil {
			t.Fatalf("%T: %v, %v", payload, refusal, err)
		}
	}
	if len(w.source.frames) != 1 {
		t.Fatal("written")
	}
	w = newWorld(t)
	grant, selected := w.resulted()
	op = w.o.ops[uid(0xad)]
	op.resultAccept, op.published = &grant, &record.Published{Grant: grant, Selected: selected, Result: *op.resultRef}
	if w.o.maybeReply(op); op.state != Resulted {
		t.Fatal("told as done")
	}
	leave, err := w.o.enter()
	if err != nil {
		t.Fatal(err)
	}
	if w.o.maybeReply(op); op.state != Replied {
		t.Fatal("not told with the right")
	}
	leave()
	if w.o.entered {
		t.Fatal("the right is still taken")
	}
}
