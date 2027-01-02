package normalnode

// Review of T6 slice 6i-2b (936f3379): the end of a node and the locks that give up. See
// REVIEW-ad5-t6-4.md, part 17.

import (
	"context"
	"errors"
	"math/rand/v2"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// inTakeover counts the goroutines that are in the takeover code of a node.
func inTakeover() (n int) {
	buf := make([]byte, 4<<20)
	for g := range strings.SplitSeq(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if strings.Contains(g, "recovery/participant.(") || strings.Contains(g, "normalnode.(*attemptWatch)") || strings.Contains(g, "normalnode.streamLedger.") {
			n++
		}
	}
	return n
}

// A held node ends at any time beside asks of all steps that end at any time, installs and looks at the
// status. The end comes, no goroutine outlives it, whoever asks later hears that nothing was looked at,
// the lifetime is free, and the next launch has each answer that was given.
func TestReviewT66i2bANodeEndsBesideAsksInstallsAndLooks(t *testing.T) {
	given := 0
	for seed := range uint64(6) {
		h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
		h.grants.say(errAway)
		n := h.start()
		door := h.steps(n)
		var mu sync.Mutex
		rng := rand.New(rand.NewPCG(seed, 6210))
		pick := func(max int) time.Duration {
			mu.Lock()
			defer mu.Unlock()
			return time.Duration(rng.IntN(max)) * time.Microsecond
		}
		answers := map[uint16]string{}
		stop := make(chan struct{})
		var wg sync.WaitGroup
		loop := func(f func()) {
			wg.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
						f()
						time.Sleep(pick(300))
					}
				}
			})
		}
		for _, step := range []uint16{participant.StepGate, participant.StepPreserve, participant.StepPromise, participant.StepRights} {
			r := h.ask(n, step)
			loop(func() {
				ctx, end := context.WithTimeout(t.Context(), pick(20000))
				defer end()
				if resp, err := askDoor(ctx, door, r); err == nil {
					mu.Lock()
					if was := answers[step]; was != "" && was != string(resp.Answer) {
						t.Errorf("seed %d: step %d has two answers", seed, step)
					}
					answers[step] = string(resp.Answer)
					mu.Unlock()
				}
			})
		}
		loop(func() { _, _ = n.InstallAuthority() })
		loop(func() { n.AdminTakeover(); n.AdminNotInstalled() })
		time.Sleep(pick(60000))
		ended := make(chan error, 1)
		go func() { ended <- n.Close() }()
		select {
		case err := <-ended:
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
		case <-time.After(gcWait):
			t.Fatalf("seed %d: the node does not end", seed)
		}
		if resp, err := askDoor(t.Context(), door, h.ask(n, participant.StepGate)); !errors.Is(err, participant.ErrNotYet) || resp.Answer != nil {
			t.Fatalf("seed %d: asked after the end: %v", seed, err)
		}
		close(stop)
		wg.Wait()
		for by := time.Now().Add(gcWait); inTakeover() != 0; time.Sleep(time.Millisecond) {
			if time.Now().After(by) {
				t.Fatalf("seed %d: %d goroutines outlive the node", seed, inTakeover())
			}
		}
		next := h.start()
		if stored := h.answersStored(next); stored < len(answers) {
			t.Fatalf("seed %d: %d answers were given and %d are stored", seed, len(answers), stored)
		}
		given += len(answers)
		if err := next.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if t.Logf("%d answers", given); given == 0 {
		t.Fatal("no answer")
	}
}

// Without the key there is no door, so the end of a node waits for nothing new, and a lock of the journals
// that is free is taken as before, also by somebody whose time is over.
func TestReviewT66i2bWithoutTheKey(t *testing.T) {
	for end := time.Now().Add(20 * time.Second); inTakeover() != 0 && time.Now().Before(end); { // a goroutine of the test before this one that is just ending
		time.Sleep(5 * time.Millisecond)
	}
	h := newHeldNode(t, nil)
	n := h.start()
	if n.takeover != nil {
		t.Fatal("a door without the key")
	}
	if err := n.EndSteps(); err != nil {
		t.Fatal(err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if inTakeover() != 0 {
		t.Fatal("a goroutine of the takeover without the key")
	}
	journals := NewSharedJournals(newSyncDisk(t), sharedLimits)
	stream := earlierJournal(id(31))
	j, err := journals.Journal(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	over, end := context.WithCancel(t.Context())
	end()
	if again, err := journals.Journal(over, stream); err != nil || again != j {
		t.Fatalf("an open journal under a ctx that is over: %v", err)
	}
}

// A lock that is tried every 5 ms is not queued for. Beside writers without a pause whoever asks for an open
// journal finds it free by luck, where before the change they had their turn after the running append. The
// catch-up asks so at each install, without the key too. It takes some tries, and it comes.
func TestReviewT66i2bAJournalIsHadBesideWritersWithoutAPause(t *testing.T) {
	disk := &hookedDisk{Simulator: newSyncDisk(t).Simulator}
	journals := NewSharedJournals(disk, segment.OriginLimits{Instance: segment.Limits{Bytes: 4 << 20, Segments: 4096}, Instances: 16})
	stream := earlierJournal(id(31))
	j, err := journals.Journal(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	slow := func() { time.Sleep(time.Millisecond) }
	disk.before.Store(&slow)
	var stop atomic.Bool
	var wg sync.WaitGroup
	writer := record.Launch{Node: stream.Origin, Incarnation: id(98)}
	for range 4 {
		wg.Go(func() {
			for !stop.Load() {
				if err := j.Exclusive(t.Context(), func() error {
					_, err := j.Append(t.Context(), ownFrameOf(t, stream, j.Next(), writer))
					return err
				}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	for by := time.Now().Add(gcWait); j.Next() < 10 && time.Now().Before(by); {
		time.Sleep(time.Millisecond)
	}
	var queued, tried time.Duration
	const rounds = 20
	for range rounds {
		began := time.Now()
		_ = j.Err() // as before
		queued += time.Since(began)
		began = time.Now()
		ctx, end := context.WithTimeout(t.Context(), gcWait)
		_, err := journals.Journal(ctx, stream)
		end()
		if err != nil {
			t.Errorf("given up: %v", err)
		}
		tried += time.Since(began)
	}
	stop.Store(true)
	wg.Wait()
	t.Logf("%d frames; a turn after %v, a try after %v", j.Next()-1, queued/rounds, tried/rounds)
}
