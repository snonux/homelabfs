package takeover

// Attacks of the independent review of T9e (docs/reviews/REVIEW-ad5-t3.md, "T9e"). A test with Shows in its name passes
// while the finding is there.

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

// B may have stopped and C has. The person moves the damaged directory as they are told. From then on nothing at this node says
// that anybody stopped, and of the next attempt, given up before its D3, that nobody needs to look.
func TestReviewT9eShowsAMovedLogHidesTheStoppedNodes(t *testing.T) {
	w, x, a, dir, _ := damagedInAWait(t)
	if before := x.At().Stand.Stopped; len(before) == 0 {
		t.Fatal("nobody was asked")
	}
	if err := x.disk.Simulator.Rename(t.Context(), dir, "kept"); err != nil {
		t.Fatal(err)
	}
	s, err := x.giveUp(a)
	if err != nil || !s.Over {
		t.Fatalf("%+v, %v", s, err)
	}
	if at := x.At(); len(s.Stopped) != 0 || len(at.Stand.Stopped) != 0 {
		t.Fatalf("cured: %+v", at)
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
	if at := x.At(); at.Stand.Person || !strings.HasPrefix(at.Stand.Needs(), "nobody needs to look") {
		t.Fatalf("cured: %+v", at.Stand)
	}
}

// A read that failed once, or bytes that a person put back: the attempt goes on. The error stays in the status, which takes it for
// one that is there now (shownController): it says to move the directory of the attempt that runs.
func TestReviewT9eShowsAnErrorThatIsOverStays(t *testing.T) {
	w, x, a, dir, heal := damagedInAWait(t)
	heal()
	asked := func() int { w.mu.Lock(); defer w.mu.Unlock(); return len(w.asked) }
	n := asked()
	at := x.until("asking again", func(at At) bool { return inAWait(at) && asked() > n+1 })
	bad := new(participant.Damaged)
	if at.Stand.Attempt != a || !at.Runs || !errors.As(at.LastErr, &bad) || bad.Path != dir {
		t.Fatalf("cured: %+v", at)
	}
	// Whoever does what it says takes the log away from the attempt that runs. It comes to D5, and its log is damaged from then on.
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
// of the asks, and says that there is no such attempt here: the audit gets "rejected", which is "nothing was done".
func TestReviewT9eShowsAnEndThatIsWrittenAndDenied(t *testing.T) {
	seen := false
	for left := range 60 {
		w := newWorld(t)
		s := w.atC()
		w.mute(nodeB)
		a := s.start(w.command())
		ctx, leave := context.WithCancel(t.Context())
		s.clock.onWait = func(int) { leave() }
		s.clock.round = time.Millisecond
		_, _ = a.Run(ctx)
		leave()
		s.disk.Left = left
		_, err := s.Start(t.Context(), naming(w, nil, a.ID()))
		s.disk.Left = -1
		if err == nil {
			break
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
		if _, err = s.End(t.Context(), id(volume), a.ID()); errors.Is(err, ErrNoAttempt) && was == nil && endOf() != nil && endOf().Problem == reasonEnded {
			seen = true
		}
	}
	if !seen {
		t.Fatal("cured")
	}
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
