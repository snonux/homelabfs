package takeover

// Attacks of the independent review of T9e (docs/reviews/REVIEW-ad5-t3.md, "T9e"). Those that showed a finding are turned
// round: they hold the cure.

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/vfs"
)

// damagedInAWait is an attempt that asked B and C to stop, waits for B, and whose log of the asks has a damaged record that
// a Run has met. heal puts the bytes back.
func damagedInAWait(t *testing.T) (w *world, x *runs, a record.UUID, dir string, heal func()) {
	t.Helper()
	w = newWorld(t)
	x = w.runnerAtC()
	x.beat.onPause = func(int) { x.disk.Left = -1 }
	w.mute(nodeB)
	a = x.begins(w.command())
	x.until("waiting", inAWait)
	dir = "asks-v1/" + id(theCluster).String() + "/" + a.String()
	name := dir + "/a00000000000000000002.hfsnask"
	at := func(b []byte, write bool) {
		f, err := x.disk.Simulator.Open(t.Context(), name, os.O_RDWR, 0)
		if err != nil {
			t.Error(err)
			return
		}
		if write {
			_, err = f.WriteAt(t.Context(), b, 40)
			err = errors.Join(err, f.Sync(t.Context()))
		} else {
			_, err = f.ReadAt(t.Context(), b, 40)
		}
		if err = errors.Join(err, f.Close()); err != nil && !errors.Is(err, io.EOF) {
			t.Error(err)
		}
	}
	whole := make([]byte, 2)
	at(whole, false)
	once := sync.OnceFunc(func() { at([]byte{0xff, 0xff}, true); x.disk.Left = 0 })
	w.mu.Lock()
	w.nodes[id(nodeB)].onAsk = func(participant.Request) { once() }
	w.nodes[id(nodeB)].reply = func(participant.Request) any { // a first NOT_YET has to be written, and that fails
		return record.StepRefusal{Verdict: record.StepNotYet, Reason: record.StepWaitsCoordination, Detail: "later"}
	}
	w.mu.Unlock()
	bad := new(participant.Damaged)
	x.until("damaged", func(at At) bool { return errors.As(at.LastErr, &bad) })
	return w, x, a, dir, func() { at(whole, true) }
}

// B may have stopped and C has. The person moves the damaged directory as they are told. The attempt log still has whom the attempt
// asked, so every stand names them, also that of the next attempt, given up before its D3, and that after a restart. If the
// log of the first attempt is moved away too, that is said, and never that nobody needs to look.
func TestReviewT9eAMovedLogKeepsTheStoppedNodes(t *testing.T) {
	w, x, a, dir, _ := damagedInAWait(t)
	before := x.At().Stand.Stopped
	if len(before) == 0 {
		t.Fatal("nobody was asked")
	}
	if err := x.disk.Simulator.Rename(t.Context(), dir, "kept"); err != nil {
		t.Fatal(err)
	}
	s, err := x.giveUp(a)
	if err != nil || !s.Over {
		t.Fatalf("%+v, %v", s, err)
	}
	if at := x.At(); !slices.Equal(s.Stopped, before) || !slices.Equal(at.Stand.Stopped, before) || !slices.Equal(x.seat.forgot, []record.UUID{a}) {
		t.Fatalf("%+v, %+v, forgot %v", s, at, x.seat.forgot)
	}
	looks := 0
	w.mu.Lock()
	w.nodes[id(nodeB)].look = func(context.Context) { // the look of the command is well, that of D1 is not
		w.mu.Lock()
		defer w.mu.Unlock()
		if looks++; looks == 2 {
			w.nodes[id(nodeB)].err = errors.New("away")
		}
	}
	w.mu.Unlock()
	b := x.begins(naming(w, nil, a))
	x.until("waiting in D1", func(at At) bool { return inAWait(at) && at.Stand.Step == "D1" })
	if _, err := x.giveUp(b); err != nil {
		t.Fatal(err)
	}
	needs := func(at At, stopped []record.UUID, unsure bool) {
		t.Helper()
		if s := at.Stand; s.Attempt != b || !s.Person || strings.Contains(s.String()+s.Needs(), "nobody needs to look") || !slices.Equal(s.Stopped, stopped) || s.Unsure != unsure || strings.Contains(s.Needs(), "takeover.stopped") != unsure {
			t.Fatalf("%v, needs %s", s, s.Needs())
		}
	}
	needs(x.At(), before, false)
	again := func() At {
		if err := errors.Join(x.Stop(time.Minute), x.seat.asks.Close()); err != nil {
			t.Fatal(err)
		}
		x = w.runner(launch(nodeC, 90), x.disk.Cut)
		return x.At()
	}
	needs(again(), before, false)
	if err := x.disk.Simulator.Rename(t.Context(), "transition-v1/"+id(theCluster).String()+"/attempts/"+a.String(), "kept-too"); err != nil {
		t.Fatal(err)
	}
	needs(again(), nil, true)
}

// A read that failed once, or bytes that a person put back: the attempt goes on. The error stays in the status as one that is
// over, so nobody is told to move the directory of the attempt that runs (shownController).
func TestReviewT9eAnErrorThatIsOverIsSaidToBe(t *testing.T) {
	w, x, a, dir, heal := damagedInAWait(t)
	if at := x.At(); !at.Fails {
		t.Fatalf("it is there now: %+v", at)
	}
	heal()
	asked := func() int { w.mu.Lock(); defer w.mu.Unlock(); return len(w.asked) }
	n := asked()
	at := x.until("asking again", func(at At) bool { return inAWait(at) && asked() > n+1 })
	bad := new(participant.Damaged)
	if at.Stand.Attempt != a || !at.Runs || !errors.As(at.LastErr, &bad) || bad.Path != dir || at.Fails {
		t.Fatalf("%+v", at)
	}
	// Whoever moves it all the same takes the log away from the attempt that runs. It comes to D5, and its log is damaged from then on.
	if err := x.disk.Simulator.Rename(t.Context(), dir, "kept"); err != nil {
		t.Fatal(err)
	}
	w.mute(nodeB)()
	if at := x.idle(); at.Stand.Name() != atD5 {
		t.Fatalf("%+v", at)
	}
	if err := errors.Join(x.Stop(time.Minute), x.seat.asks.Close()); err != nil {
		t.Fatal(err)
	}
	if next := w.runner(launch(nodeC, 90), x.disk.Cut).At(); !errors.As(next.Open, &bad) || bad.Path != dir {
		t.Fatalf("%+v", next)
	}
}

// The step log fails in the middle of a Start that takes the place of an attempt. takeover-end then ends the old one in the log
// of the asks, and says so, with the attempt that has the volume. Neither is it denied for one that has its end already.
func TestReviewT9eAnEndThatIsWrittenIsTold(t *testing.T) {
	for range 40 { // how many writes the round before leaves is by chance, and only one failed write has the case
		if endBesideAnOwner(t) {
			return
		}
	}
	t.Fatal("no attempt lost the volume before its end")
}

// endBesideAnOwner is whether the case came, over each write that can fail.
func endBesideAnOwner(t *testing.T) (seen bool) {
	t.Helper()
	for left := range 60 {
		w := newWorld(t)
		s := w.atC()
		w.mute(nodeB)
		a := s.start(w.command())
		ctx, leave := context.WithCancel(t.Context())
		s.clock.onWait = func(int) { leave() }
		s.clock.rounds(time.Millisecond)
		_, _ = a.Run(ctx)
		leave()
		s.disk.Left = left
		_, err := s.Start(t.Context(), naming(w, nil, a.ID()))
		s.disk.Left = -1
		if err == nil {
			got, err := s.End(t.Context(), id(volume), a.ID())
			if err != nil || !got.Owner.Valid() || got.Owner == a.ID() || !got.Superseded || got.Attempt != a.ID() || got.Person {
				t.Fatalf("a replaced one: %+v, %v", got, err)
			}
			return seen
		}
		endOf := func() *participant.AskEnd {
			all, err := s.asks.Attempts()
			if err != nil {
				return nil
			}
			i := slices.IndexFunc(all, func(x participant.AskedAttempt) bool { return x.Attempt == a.ID() })
			return all[i].End
		}
		was := endOf()
		got, err := s.End(t.Context(), id(volume), a.ID())
		if err != nil || got.Attempt != a.ID() || !got.Over || len(got.Stopped) == 0 || endOf() == nil {
			t.Fatalf("%d writes: %+v, %v", left, got, err)
		}
		if was == nil && endOf().Problem == reasonEnded && got.Owner.Valid() && got.Owner != a.ID() {
			seen = true
		}
	}
	t.Fatal("no start went through")
	return false
}

// Many commands at once, over nodes that answer, wait and refuse, and an end of the daemon in the middle. Never two commands,
// never an ask of an attempt that somebody was told is over, no client and no ask behind the end.
func TestReviewT9eCommandsAtOnce(t *testing.T) {
	for seed := range uint64(25) {
		w := newWorld(t)
		x := w.runnerAtC()
		var mu sync.Mutex
		over := map[record.UUID]bool{}
		w.nodes[id(nodeB)].onAsk = func(r participant.Request) {
			mu.Lock()
			defer mu.Unlock()
			if over[r.Key.Attempt] {
				t.Errorf("attempt %v asks after its end", r.Key.Attempt)
			}
		}
		var all sync.WaitGroup
		for g := range uint64(6) {
			all.Go(func() {
				r := rand.New(rand.NewPCG(seed, g))
				for range 12 {
					switch a := x.At().Stand.Attempt; r.IntN(4) {
					case 0:
						_, _ = x.give(w.command())
					case 1:
						if b, err := x.give(naming(w, nil, a)); err == nil && b != a {
							mu.Lock()
							over[a] = true
							mu.Unlock()
						}
					case 2:
						if s, err := x.giveUp(a); err == nil && s.Over {
							mu.Lock()
							over[a] = true
							mu.Unlock()
						}
					default:
						if speak := w.mute(nodeB); r.IntN(2) == 0 {
							speak()
						}
					}
				}
			})
		}
		if seed%2 == 0 {
			all.Wait()
		}
		if err := x.Stop(time.Minute); err != nil {
			t.Fatal(err)
		}
		w.mu.Lock()
		n := len(w.asked)
		w.mu.Unlock()
		all.Wait()
		if at := x.At(); at.Runs || at.Command != "" || !x.closed() || len(w.asked) != n {
			t.Fatalf("seed %d: %+v, %d asks after the end", seed, at, len(w.asked)-n)
		}
	}
}

// A repair of a journal sees each frame that an answer in the log of the asks names, in an answer that was stored and in one that
// ended the attempt: the bytes stand there as they came.
func TestReviewT9eTheRepairFindsAFrameInTheAsks(t *testing.T) {
	w := closing(t)
	s := w.atC()
	a := s.start(w.command())
	s.run(a)
	raw := asksOnDisk(t, s.disk, a.ID())
	root, err := vfs.NewSimulator(vfs.Config{Seed: 9})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []byte{nodeB, nodeC} {
		by := w.nodes[id(n)].facts.By
		q := tornwitness.Question{Stream: frame(by, record.NormalResultKind, 9).Stream, Sequence: 9}
		got, err := tornwitness.Scan(t.Context(), root, q, nil, tornwitness.Extra{Name: "asks", Data: raw})
		if err != nil || got.Clear() {
			t.Fatalf("node %d: %+v, %v", n, got, err)
		}
	}
}

// An attempt that ended before its D1, so that only the attempt log has it, and that was replaced: it is over, and no
// unknown one. One that no log has stays unknown, and so does one over another volume.
func TestReviewT9eAReplacedAttemptWithoutAsksIsKnown(t *testing.T) {
	w := newWorld(t)
	s := w.atC()
	a := s.start(w.command())
	b := s.start(naming(w, nil, a.ID()))
	got, err := s.End(t.Context(), id(volume), a.ID())
	if err != nil || got.Owner != b.ID() || !got.Over || got.Attempt != a.ID() || len(got.Stopped) != 0 {
		t.Fatalf("%+v, %v", got, err)
	}
	for _, x := range [][2]record.UUID{{id(volume), id(222)}, {id(223), a.ID()}} {
		if _, err := s.End(t.Context(), x[0], x[1]); !errors.Is(err, ErrNoAttempt) {
			t.Fatalf("%v: %v", x, err)
		}
	}
}

// The first look at the logs failed though they are open. A command that is refused shows them, by its look and before one.
func TestReviewT9eARefusedStartShowsTheLogAgain(t *testing.T) {
	for _, early := range []bool{false, true} {
		w := newWorld(t)
		x := w.runnerAtC()
		x.mu.Lock()
		x.at.Open = errors.New("a read failed")
		x.mu.Unlock()
		if early {
			if _, err := Do(t.Context(), x.Runner, "refused", func(ctx context.Context, t Turn) (int, error) { t.Reread(ctx); return 0, nil }); err != nil {
				t.Fatal(err)
			}
		} else if _, err := x.give(naming(w, nil, id(222))); len(names(err)) == 0 {
			t.Fatal(err)
		}
		if at := x.At(); at.Open != nil {
			t.Fatal(early, at.Open)
		}
	}
}

// Beside the turn one thing more is done at a time, and it is left behind as a command is. The end of the daemon says so.
func TestOneThingAsideIsLeftBehind(t *testing.T) {
	r, err := NewRunner(t.Context(), RunnerConfig{Clock: &beat{}, Patience: patience})
	if err != nil {
		t.Fatal(err)
	}
	block := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if err := r.Aside(ctx, func(context.Context) error { <-block; return nil }); !errors.Is(err, ErrHangs) {
		t.Fatal(err)
	}
	if err := r.Aside(t.Context(), func(context.Context) error { t.Error("a second one"); return nil }); !errors.Is(err, ErrRuns) {
		t.Fatal(err)
	}
	if _, err := Do(t.Context(), r, "a command", func(ctx context.Context, t Turn) (int, error) {
		t.Reread(ctx)
		_, err := t.Start(ctx, Command{})
		return 0, err
	}); err == nil || errors.Is(err, ErrRuns) {
		t.Fatal("a controller out of nothing", err)
	}
	if err := r.Stop(10 * time.Millisecond); !errors.Is(err, ErrHangs) {
		t.Fatal(err)
	}
	close(block)
	if err := errors.Join(r.Stop(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := r.Aside(t.Context(), func(context.Context) error { t.Error("behind the end"); return nil }); !errors.Is(err, ErrEnds) {
		t.Fatal(err)
	}
}
