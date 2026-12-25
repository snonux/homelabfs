package participant

// Review of T6 slice 6i-2b (936f3379): an ask ends with its time. "Shows" in a name: it passes while
// its finding is open. See REVIEW-ad5-t6-4.md, part 17.

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// nameOf is what the controller is told, or "".
func nameOf(r Request, err error) string {
	if err == nil {
		return ""
	}
	body, ok := (Refused{Err: err}).Reply(askOf(r))
	if !ok {
		return "nothing"
	}
	return body.Name()
}

// steppers counts the goroutines that are in a step, a look or a wait for one.
func steppers() int {
	buf := make([]byte, 1<<20)
	n := 0
	for g := range strings.SplitSeq(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if strings.Contains(g, "participant.(*Door).") || strings.Contains(g, "participant.(*askers).") {
			n++
		}
	}
	return n
}

func noSteppers(t *testing.T) {
	t.Helper()
	for end := time.Now().Add(patience); steppers() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d goroutines are left", steppers())
		}
	}
}

// An ask ends at any time, by its own limit, by its session or by the end of the daemon, over a disk of
// uneven speed, while somebody reads the status. A yes is always what is on the disk; a no is never a no
// for good, and nothing has stopped behind it that the node does not show; and the late answer is the
// same for the first repeat, for the second and for the next launch.
func TestReviewT66i2bAnAskThatEndsAtAnyTime(t *testing.T) {
	yes, late, partly, untouched := 0, 0, 0, 0
	for seed := range uint64(60) {
		rng := rand.New(rand.NewPCG(seed, 6200))
		root, d, door := behindDoor(t, noEmergency)
		full := d.open()
		slow := rand.New(rand.NewPCG(seed, 6201))
		step := fourSteps[rng.IntN(4)]
		ask := requestTo(t, step, launch(nodeA, life1))
		ctx, end := context.WithCancel(t.Context())
		root.set(func(_ int, op, name string) error {
			time.Sleep(time.Duration(slow.IntN(150)) * time.Microsecond)
			if seed%20 == 2 && op == "rename" && strings.Contains(name, ask.Key.Attempt.String()) {
				end() // while the answer is being stored
			}
			return nil
		})
		// The three kinds that are counted at the end are certain, however fast or slow the machine
		// is: on a fast one no time of the others may be short enough for a step that does not begin.
		switch limited := rng.IntN(3) == 0; {
		case seed%20 == 0:
			end() // over before it begins
		case seed%20 == 1:
			door.limit = time.Minute // all the time it needs
		case seed%20 == 2: // it ends with its answer under way
		case limited:
			door.limit = time.Duration(1+rng.IntN(4000)) * time.Microsecond
		default:
			time.AfterFunc(time.Duration(rng.IntN(4000))*time.Microsecond, end)
		}
		stop, watched := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(watched)
			for {
				select {
				case <-stop:
					return
				default:
					d.node.store.Traces()
					door.Asked()
					runtime.Gosched()
				}
			}
		}()
		ends := rng.IntN(5) == 0 && seed%20 > 2
		if ends {
			time.AfterFunc(time.Duration(rng.IntN(3000))*time.Microsecond, func() { door.life.end() })
		}
		var given []byte
		for i := range 2 {
			resp, err := door.Ask(ctx, controller, ask)
			switch name := nameOf(ask, err); {
			case err == nil:
				given = resp.Answer
			case name == "NOT_YET(work)" || name == "NOT_YET(not-shown)" || name == "BUSY": // also of a free place, if the time is over
			default:
				t.Fatalf("seed %d, step %d, ask %d: %s: %v", seed, step, i, name, err)
			}
			if err != nil && resp.Answer != nil {
				t.Fatalf("seed %d: a no with an answer", seed)
			}
		}
		door.ended(t)
		end()
		close(stop)
		<-watched
		stored := bytes.Clone(d.node.store.answers[ask.Key])
		traces := d.node.store.Traces()
		switch open := d.open(); {
		case open != 0 && (open != full || len(traces) != 0 || stored != nil || given != nil):
			t.Fatalf("seed %d: %d of %d rights, %+v", seed, open, full, traces)
		case open == 0 && len(traces) != 1:
			t.Fatalf("seed %d: the rights are stopped, and nobody is told: %+v", seed, traces)
		case given != nil && !bytes.Equal(given, stored):
			t.Fatalf("seed %d: an answer that is not stored", seed)
		case given != nil:
			yes++
		case stored != nil:
			late++
		case open == 0:
			partly++
		default:
			untouched++
		}
		if !ends { // else this launch answers nothing more
			door.limit = time.Minute
			for range 2 {
				resp, err := askDoor(t, door, ask)
				if err != nil || stored != nil && !bytes.Equal(resp.Answer, stored) {
					t.Fatalf("seed %d: the late answer: %v", seed, err)
				}
				if a, _, err := ReadResponse(ask, resp); err != nil || a.Results[0].Outcome != Done || a.Results[1].Outcome != Done {
					t.Fatalf("seed %d: %+v, %v", seed, a, err)
				}
				stored = resp.Answer
			}
		}
		root.set(nil)
		next := start(t, root, launch(nodeA, life2))
		if got := next.node.store.answers[ask.Key]; !bytes.Equal(got, stored) {
			t.Fatalf("seed %d: the next launch has another answer", seed)
		}
		if stored != nil && next.open() != 0 {
			t.Fatalf("seed %d: %d rights are open at the next launch", seed, next.open())
		}
	}
	noSteppers(t)
	if t.Logf("%d in time, %d stored late, %d stopped only, %d not begun", yes, late, partly, untouched); yes == 0 || late == 0 || untouched == 0 {
		t.Fatal("too few of a kind")
	}
}

// The disk hangs at each call and then fails there, after the asker has gone. The repeat gets the answer,
// or is told that a person has to look; never a no for good. What the next launch finds is what this one gave.
func TestReviewT66i2bACallThatFailsAfterTheAsk(t *testing.T) {
	answered, failed := 0, 0
	for _, step := range fourSteps {
		for at := 1; ; at++ {
			root, d, door := behindDoor(t, noEmergency)
			ask := requestTo(t, step, launch(nodeA, life1))
			ctx, end := context.WithCancel(t.Context())
			hangs, let := make(chan struct{}), make(chan struct{})
			root.set(func(n int, _, _ string) error {
				if n == at {
					close(hangs)
					<-let
					return syscall.EIO
				}
				return nil
			})
			told, all := make(chan error, 1), false
			door.limit = 3 * time.Second // so its last words are waited for 30 ms
			go func() { _, err := door.Ask(ctx, controller, ask); told <- err }()
			select {
			case <-hangs:
			case err := <-told:
				if all = true; err != nil {
					t.Fatal(err)
				}
			}
			end()
			if all { // it has no such call
				break
			}
			if name := nameOf(ask, within(t, "the asker", func() error { return <-told })); name != "NOT_YET(work)" {
				t.Fatalf("step %d, call %d: %s", step, at, name)
			}
			close(let)
			door.ended(t)
			door.limit = time.Minute
			resp, err := askDoor(t, door, ask)
			switch name := nameOf(ask, err); {
			case err == nil:
				answered++
			case name == "PERSON(store-failed)":
				failed++
			default:
				t.Fatalf("step %d, call %d: %s: %v", step, at, name, err)
			}
			if d.open() != 0 {
				t.Fatalf("step %d, call %d: %d rights are open", step, at, d.open())
			}
			root.set(nil)
			next := start(t, root, launch(nodeA, life2))
			if got := next.node.store.answers[ask.Key]; err == nil && !bytes.Equal(got, resp.Answer) {
				t.Fatalf("step %d, call %d: the next launch has another answer", step, at)
			}
		}
	}
	if t.Logf("%d answered, %d need a person", answered, failed); answered == 0 || failed == 0 {
		t.Fatal("too few of a kind")
	}
}

// Finding 75, cured (C77). Ask returns while its step still runs, and the step reads a request of its own.
// If the caller reads the next message into the same bytes, the step ends as if they had stayed: no promise
// of the other message is kept, and the repeat has to write no more often.
func TestReviewT66i2bABufferThatIsUsedAgain(t *testing.T) {
	var again [2]int // the repeats that had to write, by whether the bytes were used again
	for used := range again {
		for _, step := range []uint16{StepPromise, StepRights} {
			for at := 1; ; at++ {
				root, d, door := behindDoor(t, noEmergency)
				ask, same := requestTo(t, step, launch(nodeA, life1)), requestTo(t, step, launch(nodeA, life1))
				ctx, end := context.WithCancel(t.Context())
				hangs, let := make(chan struct{}), make(chan struct{})
				root.set(func(n int, _, _ string) error {
					if n == at {
						close(hangs)
						<-let
					}
					return nil
				})
				told, all := make(chan error, 1), false
				door.limit = 3 * time.Second
				go func() { _, err := door.Ask(ctx, controller, ask); told <- err }()
				select {
				case <-hangs:
				case err := <-told:
					if all = true; err != nil {
						t.Fatal(err)
					}
				}
				end()
				if all {
					break
				}
				if name := nameOf(ask, <-told); name != "NOT_YET(work)" {
					t.Fatal(name)
				}
				for i, c := range ask.Closes { // the next message in the same buffer is of another attempt
					if used == 1 && copy(c.Promise, promiseBytes(t, c.Predecessor, 8, 3)) != len(c.Promise) {
						t.Fatal("another length")
					}
					if used == 1 {
						ask.Closes[i] = Close{}
					}
				}
				close(let)
				door.ended(t)
				door.limit = time.Minute
				for _, v := range []byte{0x20, 0x30} {
					if f, err := d.promises.Floor(promise.Lineage{Cluster: cluster, Generation: id(3), Volume: id(v)}); err != nil || f.Promise != nil && f.Promise.Transition != id(9) {
						t.Fatalf("step %d, call %d: a promise of another attempt is kept: %+v, %v", step, at, f.Promise, err)
					}
				}
				calls := root.n
				resp, err := askDoor(t, door, same)
				if err != nil {
					t.Fatalf("step %d, call %d: %v", step, at, err)
				}
				if a, _, err := ReadResponse(same, resp); err != nil || a.Results[0].Outcome != Done || a.Results[1].Outcome != Done {
					t.Fatalf("step %d, call %d: %+v, %v", step, at, a, err)
				}
				if root.n != calls {
					again[used]++
				}
			}
		}
	}
	if t.Logf("the repeat had to write %d times, and %d with the bytes used again", again[0], again[1]); again[0] != again[1] {
		t.Fatal("the step reads what its caller has reused")
	}
}

// deafEtcd hangs in the read of a reservation, also after the end of its ctx.
type deafEtcd struct {
	*reservedAll
	slow   time.Duration // of the look at the attempt
	hang   atomic.Bool
	inside chan struct{}
	let    chan struct{}
}

func (e *deafEtcd) GetAttempt(ctx context.Context, want fsapi.UUID) (coord.AttemptRecord, error) {
	time.Sleep(e.slow)
	return (&reservedAll{attempt: id(9), counter: 2}).GetAttempt(ctx, want)
}

func (e *deafEtcd) GetReservation(ctx context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	if e.hang.Swap(false) {
		e.inside <- struct{}{}
		<-e.let
	}
	return (&reservedAll{attempt: id(9), counter: 2}).GetReservation(ctx, v)
}

// The look and the step have one end together, and a client that does not hear of it holds up only the
// place, not the asker. Once it answers nothing has begun. A session with less time than the ask, or with
// more, changes none of it.
func TestReviewT66i2bOneEndForTheLookAndTheStep(t *testing.T) {
	const limit = 4 * time.Second // half of it is the look; the rest must do to come to the reservation
	for _, session := range []time.Duration{0, time.Hour} {
		root, d, door := behindDoor(t, noEmergency)
		root.set(func(int, string, string) error { return nil })
		full := d.open()
		etcd := &deafEtcd{reservedAll: nine(), slow: limit / 2, inside: make(chan struct{}, 1), let: make(chan struct{})}
		etcd.hang.Store(true)
		door.askers.etcd, door.askers.known, door.limit = etcd, map[record.UUID]*known{}, limit
		ctx := t.Context()
		if session != 0 {
			var end context.CancelFunc
			ctx, end = context.WithTimeout(ctx, session)
			defer end()
		}
		ask := requestTo(t, StepRights, launch(nodeA, life1))
		began := time.Now()
		err := within(t, "the asker", func() error { _, err := door.Ask(ctx, controller, ask); return err })
		if took := time.Since(began); took < limit-limit/50 || took > limit+limit/3 {
			t.Fatalf("it took %v", took)
		}
		if name := nameOf(ask, err); name != "NOT_YET(work)" {
			t.Fatal(name, err)
		}
		select {
		case <-etcd.inside:
		case <-time.After(patience):
			t.Fatal("the step did not come to the reservation")
		}
		short, end := context.WithTimeout(t.Context(), 5*time.Millisecond)
		_, err = door.Ask(short, controller, ask)
		if end(); nameOf(ask, err) != "BUSY" {
			t.Fatal(err)
		}
		if _, err := door.Shut(record.Hash{}); !errors.Is(err, ErrAsked) {
			t.Fatal(err)
		}
		close(etcd.let)
		door.ended(t)
		if d.open() != full || root.n != 0 || len(d.node.store.Traces()) != 0 {
			t.Fatalf("%d of %d rights, %d calls to the disk", d.open(), full, root.n)
		}
	}
	noSteppers(t)
}

// The end of the daemon beside a look whose client hears nothing: End waits for no look, which touches
// nothing of the node, and the goroutine is gone once the client answers.
func TestReviewT66i2bTheEndBesideALookThatHangs(t *testing.T) {
	root, d, door := behindDoor(t, noEmergency)
	root.set(func(int, string, string) error { return nil })
	full := d.open()
	etcd := &lateEtcd{reservedAll: nine(), inside: make(chan struct{}, 1), let: make(chan struct{}), attempt: id(9)}
	door.askers.etcd, door.askers.known = etcd, map[record.UUID]*known{}
	ask := requestTo(t, StepGate, launch(nodeA, life1))
	told := make(chan error, 1)
	go func() { _, err := askDoor(t, door, ask); told <- err }()
	<-etcd.inside
	if err := within(t, "the end", door.End); err != nil {
		t.Fatal(err)
	}
	if name := nameOf(ask, within(t, "the asker", func() error { return <-told })); name != "NOT_YET(not-shown)" {
		t.Fatal(name)
	}
	for by := time.Now().Add(patience); steppers() != 1; time.Sleep(time.Millisecond) {
		if time.Now().After(by) {
			t.Fatalf("%d goroutines, not the look alone", steppers())
		}
	}
	close(etcd.let)
	noSteppers(t)
	if d.open() != full || root.n != 0 {
		t.Fatal("something began after the end")
	}
}

// for10 is the request of attempt 10, at higher counters than attempt 9.
func for10(t *testing.T, step uint16, to record.Launch) Request {
	r := requestTo(t, step, to)
	r.Key.Attempt = id(10)
	for i := range r.Closes {
		r.Closes[i].Promise = promiseBytes(t, r.Closes[i].Predecessor, 10, 3)
	}
	return r
}

// A C1 or C2 over two predecessors whose time ends when the promise for the first one is kept. It is no
// answer. The same launch ends it at the repeat. After a restart the first authority is closed, no answer
// is there, and the new launch answers both when it is asked. If another attempt with higher counters comes
// in between, it gets both, and the first attempt is told that it was superseded, never that it is done.
func TestReviewT66i2bAPromiseForOneOfTwo(t *testing.T) {
	halves := 0
	for _, step := range []uint16{StepPromise, StepRights} {
		for _, then := range []string{"repeat", "restart", "other", "restart, other"} {
			for at := 1; ; at++ {
				self := launch(nodeA, life1)
				root, d, door := behindDoor(t, noEmergency)
				ctx, end := context.WithCancel(t.Context())
				reached := false
				root.set(func(n int, _, _ string) error {
					if n == at {
						reached = true
						end()
					}
					return nil
				})
				_, err := door.Ask(ctx, controller, requestTo(t, step, self))
				end()
				door.ended(t)
				root.set(nil)
				if !reached {
					break
				}
				if d.closed() != 1 {
					continue // the promise is kept for none, or for both
				}
				halves++
				if name := nameOf(requestTo(t, step, self), err); name != "NOT_YET(work)" || len(d.node.store.answers) != 0 || d.open() != 0 {
					t.Fatalf("%s, %d answers, %d rights", name, len(d.node.store.answers), d.open())
				}
				if strings.HasPrefix(then, "restart") {
					self = launch(nodeA, life2)
					d = start(t, root, self)
					door.node = d.node
					if d.closed() != 1 || len(d.node.store.answers) != 0 {
						t.Fatalf("after a restart %d are closed", d.closed())
					}
				}
				want := Done
				if strings.HasSuffix(then, "other") {
					want = Superseded
					door.askers.etcd, door.askers.known = &reservedAll{attempt: id(10), counter: 3}, map[record.UUID]*known{}
					r := for10(t, step, self)
					resp, err := askDoor(t, door, r)
					if err != nil {
						t.Fatal(err)
					}
					if a, _, err := ReadResponse(r, resp); err != nil || a.Results[0].Outcome != Done || a.Results[1].Outcome != Done {
						t.Fatalf("%s: the other attempt: %+v, %v", then, a, err)
					}
					door.askers.etcd, door.askers.known = nine(), map[record.UUID]*known{}
				}
				r := requestTo(t, step, self)
				resp, err := askDoor(t, door, r)
				if err != nil {
					t.Fatalf("%s: %v", then, err)
				}
				if a, _, err := ReadResponse(r, resp); err != nil || a.Results[0].Outcome != want || a.Results[1].Outcome != want {
					t.Fatalf("%s: %+v, %v", then, a, err)
				}
				if d.closed() != 2 || d.open() != 0 {
					t.Fatalf("%s: %d closed, %d rights open", then, d.closed(), d.open())
				}
			}
		}
	}
	if t.Logf("%d times one of two", halves); halves < 8 {
		t.Fatal("too few")
	}
}
