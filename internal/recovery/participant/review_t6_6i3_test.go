package participant

// Review of T6 slice 6i-3 with C77 (865110e5): the place, and who goes first. "Shows" in a name: it passes
// while its finding is open. See REVIEW-ad5-t6-4.md, part 18.

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The place against a model of it, in 400 lives of 200 moves, each in any order: a step that begins and ends,
// three installs that try, end or give up, and marks whose time is over. It is taken by one at a time; whoever
// is refused hears why; a mark is there only for an install that a step refused and that had no turn since.
func TestReviewT66i3ThePlaceAgainstAModel(t *testing.T) {
	entered, turns, kept := 0, 0, 0
	for seed := range uint64(400) {
		rng := rand.New(rand.NewPCG(seed, 6300))
		door := &Door{}
		p := &door.place
		p.marks, p.markFor = map[waiter]mark{}, time.Hour
		key := requestTo(t, StepGate, launch(nodeA, life1)).Key
		var step, install bool
		var leave func()
		var done func(bool)
		waits := map[record.Hash]bool{}
		for move := range 200 {
			by := record.Hash{byte(rng.IntN(4))} // 0: an install without a chance
			switch what := rng.IntN(12); {
			case what < 4:
				l, err := p.enter(key)
				want := error(nil)
				switch {
				case step:
					want = ErrBusy
				case install || len(waits) > 0:
					want = ErrInstalling
				}
				if !errors.Is(err, want) || (err == nil) != (want == nil) {
					t.Fatalf("seed %d, move %d: an ask: %v, not %v", seed, move, err, want)
				}
				if at, ok := errors.AsType[*atError](err); err != nil && (!ok || at.since.IsZero()) {
					t.Fatalf("seed %d: since when? %v", seed, err)
				}
				if err == nil {
					step, leave = true, l
					entered++
				} else if len(waits) > 0 {
					kept++
				}
			case what < 7:
				d, err := door.Shut(by)
				switch {
				case step:
					if !errors.Is(err, ErrAsked) || errors.Is(err, ErrOtherInstall) {
						t.Fatalf("seed %d, move %d: beside a step: %v", seed, move, err)
					}
					if by != (record.Hash{}) {
						waits[by] = true
					}
				case install:
					if !errors.Is(err, ErrOtherInstall) || errors.Is(err, ErrAsked) {
						t.Fatalf("seed %d, move %d: beside an install: %v", seed, move, err)
					}
				case err != nil:
					t.Fatalf("seed %d, move %d: a free place: %v", seed, move, err)
				default:
					install, done = true, d
					delete(waits, by)
					turns++
				}
			case what < 9 && step:
				leave()
				step = false
			case what < 9 && install:
				in := rng.IntN(4) == 0
				done(in)
				install = false
				if in {
					clear(waits)
				}
			case what == 9:
				door.GiveUp(by)
				delete(waits, by)
			case what == 10:
				if m, ok := p.marks[waiter{by: by}]; ok { // nobody repeated it for its whole time
					m.until = time.Now()
					p.marks[waiter{by: by}] = m
					delete(waits, by)
				}
			}
			if step && install || p.since.IsZero() == (step || install) {
				t.Fatalf("seed %d, move %d: step %v, install %v", seed, move, step, install)
			}
			for w := range waits {
				if _, ok := p.marks[waiter{by: w}]; !ok {
					t.Fatalf("seed %d, move %d: the mark of %x is lost", seed, move, w[:1])
				}
			}
		}
	}
	t.Logf("%d steps, %d turns of installs, %d asks behind a mark", entered, turns, kept)
}

// Two installs that try again and again, and eight askers without a pause, over a disk that takes its time.
// All get their turns, the asks their answers; and from a refusal beside a step until the next try of that
// install no other step begins.
func TestReviewT66i3AsksAndInstallsTakeTurns(t *testing.T) {
	const each = 15
	root, d, door := behindDoor(t, noEmergency)
	root.set(func(int, string, string) error { time.Sleep(50 * time.Microsecond); return nil })
	begun := func() (n int64) { // steps that got the place are counted under its lock
		door.place.Lock()
		defer door.place.Unlock()
		return door.place.since.UnixNano()
	}
	var wg sync.WaitGroup
	end := time.Now().Add(patience)
	for i := range 8 {
		ask := requestTo(t, fourSteps[i%4], launch(nodeA, life1))
		wg.Go(func() {
			var first []byte
			for got := 0; got < each; {
				resp, err := door.Ask(t.Context(), controller, ask)
				switch name := nameOf(ask, err); {
				case err == nil && (first == nil || bytes.Equal(first, resp.Answer)):
					first = resp.Answer
					got++
				case name == "BUSY" || name == "NOT_YET(not-shown)":
				default:
					t.Errorf("%s: %v", name, err)
					return
				}
				if time.Now().After(end) {
					t.Errorf("asker %d has %d answers", i, got)
					return
				}
			}
		})
	}
	for i := range 2 {
		by := record.Hash{byte(i + 1)}
		wg.Go(func() {
			refusedAt := int64(0)
			for turns := 0; turns < each; time.Sleep(200 * time.Microsecond) {
				if time.Now().After(end) {
					t.Errorf("install %d had %d turns", i, turns)
					return
				}
				before := begun()
				done, err := door.Shut(by)
				switch {
				case err == nil:
					turns++
					refusedAt = 0
					time.Sleep(100 * time.Microsecond)
					done(false)
				case errors.Is(err, ErrAsked):
					// The step that is here now is the one of the first refusal, if there was one.
					if after := begun(); refusedAt != 0 && after != refusedAt && after > 0 {
						door.place.Lock()
						isStep := door.place.step != nil
						door.place.Unlock()
						if isStep {
							t.Errorf("another step went before install %d", i)
						}
					} else if refusedAt == 0 && before == after && after > 0 {
						refusedAt = after
					}
				case !errors.Is(err, ErrOtherInstall):
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	door.ended(t)
	if len(d.node.store.answers) != 4 {
		t.Fatalf("%d answers", len(d.node.store.answers))
	}
}

// An install leaves its mark beside a step whose disk hangs, and never comes back: its launch, its session or
// its patience ended. The step ends behind its time. The controller hears BUSY with the install and since
// when, and gets the stored answer as soon as the mark is over; the next launch knows of no mark.
func TestReviewT66i3AMarkOfAnInstallThatIsGone(t *testing.T) {
	root, d, door := behindDoor(t, noEmergency)
	hangs, let := make(chan struct{}), make(chan struct{})
	root.set(func(n int, _, _ string) error {
		if n == 1 {
			close(hangs)
			<-let
		}
		return nil
	})
	ask := requestTo(t, StepGate, launch(nodeA, life1))
	ctx, gone := context.WithCancel(t.Context())
	told := make(chan error, 1)
	go func() { _, err := door.Ask(ctx, controller, ask); told <- err }()
	<-hangs
	door.place.markFor = 300 * time.Millisecond
	marked := time.Now()
	if _, err := door.Shut(record.Hash{7}); !errors.Is(err, ErrAsked) {
		t.Fatal(err)
	}
	gone()
	door.place.Lock()
	step := door.place.step
	door.place.Unlock()
	if step == nil {
		t.Fatal("the place is free beside a step")
	}
	close(let)
	if err := <-told; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	waited := false
	for end := time.Now().Add(patience); ; time.Sleep(time.Millisecond) {
		resp, err := askDoor(t, door, ask)
		if err == nil {
			if time.Since(marked) < 300*time.Millisecond || !bytes.Equal(resp.Answer, d.node.store.answers[ask.Key]) {
				t.Fatalf("after %v", time.Since(marked))
			}
			break
		}
		body, ok := (Refused{Err: err}).Reply(askOf(ask))
		if !ok || body.Name() != "BUSY" || time.Now().After(end) {
			t.Fatalf("%+v: %v", body, err)
		}
		if strings.Contains(body.Detail, "waits and goes first") {
			waited = waited || body.Waiting <= uint64(time.Since(marked).Milliseconds())
		}
	}
	if !waited && time.Since(marked) < 400*time.Millisecond {
		t.Fatal("the mark kept nobody out")
	}
	root.set(nil)
	next := start(t, root, launch(nodeA, life2))
	door.node = next.node
	clear(door.place.marks) // which are in memory only
	if resp, err := askDoor(t, door, ask); err != nil || !bytes.Equal(resp.Answer, d.node.store.answers[ask.Key]) {
		t.Fatalf("the next launch: %v", err)
	}
}

// C77 under the race detector. The caller uses every byte of its request again the moment Ask returns, by a
// session that ended at any time. At the end the answer is that of the request, whole.
func TestReviewT66i3EveryByteIsTheCallersAgain(t *testing.T) {
	for seed := range uint64(40) {
		rng := rand.New(rand.NewPCG(seed, 6301))
		root, d, door := behindDoor(t, noEmergency)
		root.set(func(int, string, string) error { time.Sleep(100 * time.Microsecond); return nil })
		step := fourSteps[rng.IntN(4)]
		for i := range 4 {
			ask := requestTo(t, step, launch(nodeA, life1))
			ctx, end := context.WithCancel(t.Context())
			switch i {
			case 0:
				end()
			case 1, 2:
				time.AfterFunc(time.Duration(rng.IntN(3000))*time.Microsecond, end)
			}
			_, _ = door.Ask(ctx, controller, ask)
			for j := range ask.Closes {
				for k := range ask.Closes[j].Promise {
					ask.Closes[j].Promise[k] = 0xff
				}
				ask.Closes[j] = Close{Predecessor: record.Hash{0xff}, Promise: []byte{1}}
			}
			end()
		}
		door.ended(t)
		ask := requestTo(t, step, launch(nodeA, life1))
		resp, err := askDoor(t, door, ask)
		if err != nil {
			t.Fatal(err)
		}
		if a, _, err := ReadResponse(ask, resp); err != nil || a.Results[0].Outcome != Done || a.Results[1].Outcome != Done || !bytes.Equal(resp.Answer, d.node.store.answers[ask.Key]) {
			t.Fatalf("seed %d: %+v, %v", seed, a, err)
		}
	}
}

// The bound of the copy is that of the message: what the codec takes is copied, and one byte more is neither
// sent nor copied. A promise of that size does not exist, so the codec is asked with its size alone.
func TestReviewT66i3TheBoundIsThatOfAMessage(t *testing.T) {
	r := sized(t, requestTo(t, StepPromise, launch(nodeA, life1)), 1, 1)
	encoded := func(r Request) int {
		there := record.ControlHeader{Authority: r.Closes[0].Predecessor, Closure: id(1), Sender: launch(nodeB, life1), Receiver: launch(nodeA, life1), Session: id(4)}
		b, err := record.EncodeControl(record.NormalControl{Header: there, Payload: askOf(r)})
		if err != nil {
			t.Fatal(err)
		}
		return len(b)
	}
	without := encoded(r)
	size := 4
	for _, c := range r.Closes {
		size += len(c.Predecessor) + 4 + len(c.Promise)
	}
	grown := sized(t, requestTo(t, StepPromise, launch(nodeA, life1)), 3, 1)
	more := 4
	for _, c := range grown.Closes {
		more += len(c.Predecessor) + 4 + len(c.Promise)
	}
	if encoded(grown)-without != more-size {
		t.Fatalf("a message grows by %d, the count by %d", encoded(grown)-without, more-size)
	}
	r.Closes[1].Promise = make([]byte, record.MaxStepCloses-size+len(r.Closes[1].Promise))
	if _, err := r.own(); err != nil {
		t.Fatal(err)
	}
	r.Closes[1].Promise = append(r.Closes[1].Promise, 0)
	_, err := r.own()
	if why, ok := errors.AsType[*Refusal](err); !ok || why.Reason != ReasonSize {
		t.Fatal(err)
	}
}

// One controller is told BUSY for as long as its own first sending hangs at the disk, whatever it sends. No
// such answer is one for good, none reads as an answer, and the one step that ran gives the same bytes to all.
func TestReviewT66i3BusyIsNeverForGood(t *testing.T) {
	root, d, door := behindDoor(t, noEmergency)
	hangs, let := make(chan struct{}), make(chan struct{})
	root.set(func(n int, _, _ string) error {
		if n == 1 {
			close(hangs)
			<-let
		}
		return nil
	})
	ask := requestTo(t, StepRights, launch(nodeA, life1))
	var given [9][]byte
	var busy atomic.Int64
	var wg sync.WaitGroup
	send := func(i int) {
		for end := time.Now().Add(patience); ; time.Sleep(time.Millisecond) {
			resp, err := askDoor(t, door, ask)
			if err == nil {
				given[i] = resp.Answer
				return
			}
			body, ok := (Refused{Err: err}).Reply(askOf(ask))
			if !ok || body.Verdict != record.StepBusy || body.Reason != 0 || resp.Answer != nil || time.Now().After(end) {
				t.Errorf("%+v: %v", body, err)
				return
			}
			busy.Add(1)
		}
	}
	wg.Go(func() { send(0) })
	<-hangs
	for i := 1; i < len(given); i++ {
		wg.Go(func() { send(i) })
	}
	for busy.Load() < 50 && !t.Failed() {
		time.Sleep(time.Millisecond)
	}
	if len(d.node.store.answers) != 0 { // the step that would write it hangs
		t.Error("an answer beside a disk that hangs")
	}
	close(let)
	wg.Wait()
	for _, g := range given {
		if !bytes.Equal(g, given[0]) || g == nil {
			t.Fatal("not one answer for all")
		}
	}
}

// Finding 78. An ask can come to the place when its time is over and its asker has gone. It finds the place
// free, has it for a moment, and does nothing there; whoever comes in that moment is told BUSY. Before, he
// waited. So a test that repeats an ask has to wait for the step, and not only for a free place.
func TestReviewT66i3AnAskThatComesLateToThePlace(t *testing.T) {
	late, let, calls := make(chan struct{}), make(chan struct{}), 0
	inside, on := make(chan struct{}), make(chan struct{})
	root, d, door := behindDoor(t, noEmergency)
	door.barred = func() error {
		switch calls++; calls {
		case 1: // the machine is busy: the step is not on yet
			close(late)
			<-let
		case 2: // it has the place, and ends without a look at the node
			close(inside)
			<-on
		}
		return nil
	}
	root.set(func(int, string, string) error { return nil })
	ask := requestTo(t, StepGate, launch(nodeA, life1))
	ctx, gone := context.WithCancel(t.Context())
	door.limit = 5 * time.Second
	told := make(chan error, 1)
	go func() { _, err := door.Ask(ctx, controller, ask); told <- err }()
	<-late
	gone()
	if err := <-told; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if done, err := door.Shut(record.Hash{}); err != nil {
		t.Fatalf("the place is not free: %v", err)
	} else {
		done(false)
	}
	close(let)
	<-inside
	if _, err := askDoor(t, door, ask); nameOf(ask, err) != "BUSY" {
		t.Fatalf("beside an ask that is over: %v", err)
	}
	close(on)
	door.ended(t)
	if root.n != 0 || len(d.node.store.Traces()) != 0 || len(d.node.store.answers) != 0 {
		t.Fatalf("it did something: %d calls", root.n)
	}
	if _, err := askDoor(t, door, ask); err != nil {
		t.Fatal(err)
	}
}
