package participant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// An ask ends with its time (T6 slice 6i-2b, task ad5;
// docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "An ask and its time").

const (
	shortAsk = 100 * time.Millisecond // the time of an ask in these tests, where a disk hangs in it
	patience = 30 * time.Second       // for what has to come, on a machine under load
)

// within runs f, which has to return long before a disk that hangs lets anybody go.
func within[T any](t *testing.T, what string, f func() T) T {
	t.Helper()
	came := make(chan T, 1)
	go func() { came <- f() }()
	select {
	case got := <-came:
		return got
	case <-time.After(patience):
		t.Fatalf("%s waits for the disk", what)
	}
	panic("unreachable")
}

// ended waits until no step runs.
func (d *Door) ended(t *testing.T) {
	t.Helper()
	for end := time.Now().Add(patience); ; time.Sleep(time.Millisecond) {
		d.life.Lock()
		steps := len(d.life.steps) // also one that has not come to the place yet
		d.life.Unlock()
		if done, err := d.Shut(record.Hash{}); err == nil {
			if done(false); steps == 0 {
				return
			}
		}
		if time.Now().After(end) {
			t.Fatal("the step keeps the door")
		}
	}
}

// A disk hangs at each call of each step, and the ask ends while it does. Whoever asked is told in time that
// work goes on. Until the disk returns, the step keeps the place and the door: another ask hears BUSY,
// and neither an install nor other steps get in. If the answer is complete then, it is stored and the
// repeat gets it; else the repeat does the rest.
func TestADiskThatHangsHoldsNoAsker(t *testing.T) {
	self, calls := launch(nodeA, life1), 0
	for _, step := range fourSteps {
		for at := 1; ; at++ {
			root, d, door := behindDoor(t, noEmergency)
			ask := requestTo(t, step, self)
			door.limit = 3 * time.Second // so its last words are waited for 30 ms
			ctx, end := context.WithCancel(t.Context())
			hangs, let := make(chan struct{}), make(chan struct{})
			storing := false // of the answer; else the promise of a predecessor, and there may be another
			root.set(func(n int, _, name string) error {
				if n == at {
					storing = strings.HasPrefix(name, Directory) || step == StepGate || step == StepPreserve
					close(hangs)
					<-let
				}
				return nil
			})
			told := make(chan error, 1)
			go func() { _, err := door.Ask(ctx, controller, ask); told <- err }()
			var first error
			select {
			case <-hangs:
				end()
				first = within(t, "the asker", func() error { return <-told })
			case first = <-told:
			}
			if first == nil { // it has no such call
				end()
				if at < 5 {
					t.Fatalf("step %d has %d calls", step, at-1)
				}
				break
			}
			calls++
			refusedAs(t, ask, first, "NOT_YET(work)")
			if d.open() != 0 {
				t.Fatalf("step %d, call %d: rights are open", step, at)
			}
			if _, err := door.Shut(record.Hash{}); !errors.Is(err, ErrAsked) {
				t.Fatalf("step %d, call %d: an install beside it: %v", step, at, err)
			}
			if err := door.Open(Config{}, noEmergency); !errors.Is(err, ErrAsked) || door.node != d.node {
				t.Fatalf("step %d, call %d: other steps beside it: %v", step, at, err)
			}
			// Its last words may take their time now: 30 ms are short for a busy machine, and then
			// it would hear only that work goes on.
			door.limit = 100 * patience
			refusedAs(t, ask, within(t, "the repeat", func() error { _, err := door.Ask(ctx, controller, ask); return err }), "BUSY")
			close(let)
			door.ended(t)
			door.limit = time.Minute
			writes := root.n
			resp, err := askDoor(t, door, ask)
			if err != nil || storing && root.n != writes || len(d.node.store.answers) != 1 {
				t.Fatalf("step %d, call %d: the repeat: %v, %d more calls, %d answers", step, at, err, root.n-writes, len(d.node.store.answers))
			}
			if a, _, err := ReadResponse(ask, resp); err != nil || a.Results[0].Outcome != Done {
				t.Fatalf("step %d, call %d: %+v, %v", step, at, a, err)
			}
		}
	}
	t.Logf("%d calls", calls)
}

// C67: the time ends while the last reservation is read, which is right before the rights stop. They do
// not, and nothing is stored or noted. In time the same request does its work, and its stored answer is
// not given after the time either.
func TestNothingBeginsAfterTheTimeOfAnAsk(t *testing.T) {
	for _, step := range fourSteps {
		etcd := nine()
		root, d, door := asked(t, etcd)
		root.set(func(int, string, string) error { return nil }) // it counts
		ask, open := requestTo(t, step, launch(nodeA, life1)), d.open()
		ctx, end := context.WithCancel(t.Context())
		etcd.reading = end
		_, err := door.Ask(ctx, controller, ask)
		refusedAs(t, ask, err, "NOT_YET(work)")
		if d.open() != open || open == 0 || root.n != 0 || len(d.node.store.Traces()) != 0 {
			t.Fatalf("step %d: %d of %d rights, %d calls, %+v", step, d.open(), open, root.n, d.node.store.Traces())
		}
		etcd.reading = nil
		if _, err := askDoor(t, door, ask); err != nil || d.open() != 0 {
			t.Fatal(err)
		}
		calls := 0
		ctx, end = context.WithCancel(t.Context())
		door.barred = func() error {
			if calls++; calls == 2 { // the last look before the stored answer goes out
				end()
			}
			return nil
		}
		resp, err := door.Ask(ctx, controller, ask)
		if resp.Answer != nil || calls != 2 {
			t.Fatalf("step %d: a stored answer after the time, %d looks", step, calls)
		}
		refusedAs(t, ask, err, "NOT_YET(work)")
	}
}

// lateEtcd hangs in the read of an attempt, also after the end of its ctx, as a client can.
type lateEtcd struct {
	*reservedAll
	reads   atomic.Int64
	inside  chan struct{}
	let     chan struct{}
	attempt record.UUID
}

func (e *lateEtcd) GetAttempt(ctx context.Context, want fsapi.UUID) (coord.AttemptRecord, error) {
	e.reads.Add(1)
	if want == e.attempt {
		e.inside <- struct{}{}
		<-e.let
	}
	return (&reservedAll{attempt: id(9), counter: 2}).GetAttempt(ctx, want)
}

// The rest of C45: one look at a time for each asking node. A second one is told so at once and reads
// nothing; one whose right is known, or from another node, goes on. The mark goes with the look.
func TestOneLookForEachAskingNode(t *testing.T) {
	_, d, door := behindDoor(t, noEmergency)
	etcd := &lateEtcd{reservedAll: nine(), inside: make(chan struct{}, 1), let: make(chan struct{}), attempt: id(0x99)}
	door.askers.etcd, door.askers.known = etcd, map[record.UUID]*known{}
	ask := requestTo(t, StepGate, launch(nodeA, life1))
	stranger := launch(nodeC, life1)
	wrong := ask
	wrong.Key.Attempt = etcd.attempt
	told := make(chan error, 1)
	door.limit = shortAsk // of the first one only
	go func() { _, err := door.Ask(t.Context(), stranger, wrong); told <- err }()
	<-etcd.inside
	if err := within(t, "the first look", func() error { return <-told }); !errors.Is(err, ErrNotYet) {
		t.Fatal(err)
	}
	door.limit = time.Hour // so whoever waits is found
	for _, from := range []record.Launch{stranger, launch(nodeC, life2)} {
		for _, r := range []Request{wrong, ask} {
			err := within(t, "a second look", func() error { _, err := door.Ask(t.Context(), from, r); return err })
			if body, ok := (Refused{Err: err}).Reply(askOf(r)); !ok || body.Name() != "NOT_YET(not-shown)" || body.Detail != "" || etcd.reads.Load() != 1 {
				t.Fatalf("%s, %+v, %d reads", body.Name(), body, etcd.reads.Load())
			}
		}
	}
	for range 2 { // of the controller at another node; then it is known
		if err := within(t, "the controller", func() error { _, err := askDoor(t, door, ask); return err }); err != nil {
			t.Fatal(err)
		}
	}
	if etcd.reads.Load() != 2 || len(d.node.store.answers) != 1 {
		t.Fatalf("%d reads", etcd.reads.Load())
	}
	close(etcd.let)
	for end := time.Now().Add(patience); ; time.Sleep(time.Millisecond) {
		_, err := door.Ask(t.Context(), stranger, ask)
		if _, looked := errors.AsType[*noRightError](err); looked {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("no look for this node any more: %v", err)
		}
	}
}

// The end of the daemon: a step that waits for admitted work gives up at once, and one at a disk that
// hangs is waited for. The door is shut for good, for looks at etcd too.
func TestTheEndOfTheDaemonEndsTheSteps(t *testing.T) {
	for _, hang := range []bool{false, true} {
		root, d, door := behindDoor(t, noEmergency)
		ask := requestTo(t, StepPreserve, launch(nodeA, life1))
		hangs, let := make(chan struct{}), make(chan struct{})
		var release func()
		if hang {
			root.set(func(n int, _, _ string) error {
				if n == 1 {
					close(hangs)
					<-let
				}
				return nil
			})
		} else {
			var err error
			if release, err = d.rights[0].Admit(); err != nil {
				t.Fatal(err)
			}
		}
		told := make(chan error, 1)
		go func() { _, err := askDoor(t, door, ask); told <- err }()
		if hang {
			<-hangs
		} else {
			<-d.rights[0].Stopped()
		}
		ended := make(chan error, 1)
		go func() { ended <- door.End() }()
		refusedAs(t, ask, within(t, "the asker", func() error { return <-told }), "NOT_YET(work)")
		if hang {
			select {
			case err := <-ended:
				t.Fatalf("the end does not wait for the disk: %v", err)
			case <-time.After(50 * time.Millisecond):
			}
			close(let)
		}
		if err := within(t, "the end", func() error { return <-ended }); err != nil {
			t.Fatal(err)
		}
		if stored := len(d.node.store.answers); (stored == 1) != hang {
			t.Fatalf("hang %v: %d answers", hang, stored)
		}
		etcd := nine()
		door.askers.etcd, door.askers.known = etcd, map[record.UUID]*known{}
		calls := root.n
		_, err := askDoor(t, door, ask)
		if body, ok := (Refused{Err: err}).Reply(askOf(ask)); !ok || body.Name() != "NOT_YET(not-shown)" || len(etcd.reads) != 0 || root.n != calls {
			t.Fatalf("asked after the end: %v, %v", err, etcd.reads)
		}
		if _, err := door.begin(ask); !errors.Is(err, ErrBusy) {
			t.Fatalf("a step after the end: %v", err)
		}
		if err := door.End(); err != nil {
			t.Fatalf("a second end: %v", err)
		}
		if release != nil {
			release()
		}
	}
}

// C68: a disk that never returns. The end waits as long as one ask, and says which step it is.
func TestTheEndOfTheDaemonBesideADiskThatNeverReturns(t *testing.T) {
	root, _, door := behindDoor(t, noEmergency)
	door.limit = 5 * time.Second // enough to come to the disk, or the test hangs
	ask := requestTo(t, StepGate, launch(nodeA, life1))
	hangs, let := make(chan struct{}), make(chan struct{})
	root.set(func(n int, _, _ string) error {
		if n == 1 {
			close(hangs)
			<-let
		}
		return nil
	})
	told := make(chan error, 1)
	go func() { _, err := askDoor(t, door, ask); told <- err }()
	<-hangs
	began := time.Now()
	err := within(t, "the end", door.End)
	if !errors.Is(err, ErrHangs) || !strings.Contains(err.Error(), ask.Key.Attempt.String()) || time.Since(began) < door.limit {
		t.Fatalf("after %v: %v", time.Since(began), err)
	}
	close(let)
	if err := <-told; err == nil {
		t.Fatal("an answer over a disk that never returned")
	}
	door.ended(t)
	if err := door.End(); err != nil {
		t.Fatal(err)
	}
}

// C2 at a node whose promises somebody else writes, on a disk that hangs: a loss record, or the startup
// floor of another volume. The step waits for that lock no longer than its ask, and then it is over.
func TestAStepWaitsForNoOtherWriteOfThePromises(t *testing.T) {
	for _, step := range []uint16{StepPromise, StepRights} {
		root, d, door := behindDoor(t, noEmergency)
		stored := requestTo(t, StepPromise, launch(nodeA, life1))
		if step == StepRights { // then the promise of C1 is looked for on the disk first
			if _, err := askDoor(t, door, stored); err != nil {
				t.Fatal(err)
			}
		}
		other := authority(0x40)
		hangs, let, wrote := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		first := true
		root.set(func(int, string, string) error {
			if first {
				first = false
				close(hangs)
				<-let
			}
			return nil
		})
		go func() { wrote <- d.promises.Retire(context.Background(), other, lossOf(t, other)) }()
		<-hangs
		door.limit = shortAsk
		ask := requestTo(t, step, launch(nodeA, life1))
		refusedAs(t, ask, within(t, "the asker", func() error { _, err := askDoor(t, door, ask); return err }), "NOT_YET(work)")
		door.ended(t) // while the disk still hangs
		close(let)
		if err := <-wrote; err != nil {
			t.Fatal(err)
		}
		door.limit = time.Minute
		if _, err := askDoor(t, door, ask); err != nil {
			t.Fatal(err)
		}
	}
}

// Asks of both kinds, installs and the end of the daemon at any time: no step runs after End, never two at
// once, and no install beside one.
func TestAsksInstallsAndTheEnd(t *testing.T) {
	root, d, door := behindDoor(t, noEmergency)
	door.limit = 5 * time.Second
	var running, most, installs atomic.Int64
	root.set(func(int, string, string) error {
		most.Store(max(most.Load(), running.Add(1)))
		time.Sleep(100 * time.Microsecond)
		running.Add(-1)
		return nil
	})
	stop, all := make(chan struct{}), make(chan struct{}, 7)
	loop := func(f func()) {
		go func() {
			defer func() { all <- struct{}{} }()
			for {
				select {
				case <-stop:
					return
				default:
					f()
				}
			}
		}()
	}
	for _, step := range fourSteps {
		r := requestTo(t, step, launch(nodeA, life1))
		loop(func() {
			ctx, end := context.WithTimeout(t.Context(), 3*time.Millisecond)
			defer end()
			_, _ = door.Ask(ctx, controller, r)
			time.Sleep(500 * time.Microsecond)
		})
		if step == StepGate {
			loop(func() { _, _ = door.Ask(t.Context(), controller, r); time.Sleep(time.Millisecond) })
		}
	}
	loop(func() {
		if done, err := door.Shut(record.Hash{}); err == nil {
			if running.Load() != 0 {
				t.Error("an install beside a step")
			}
			installs.Add(1)
			done(false)
		}
		time.Sleep(50 * time.Microsecond)
	})
	loop(func() { d.node.store.Traces(); door.Asked() })
	answered := func(a Trace) bool { return len(a.Steps) > 0 }
	for end := time.Now().Add(patience); (installs.Load() < 10 || len(door.Asked()) == 0 || !slices.ContainsFunc(d.node.store.Traces(), answered)) && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if err := door.End(); err != nil {
		t.Error(err)
	}
	calls := root.n // nobody else counts any more
	time.Sleep(5 * time.Millisecond)
	close(stop)
	for range 7 {
		<-all
	}
	if root.n != calls || most.Load() > 1 {
		t.Fatalf("%d calls after the end, %d at once", root.n-calls, most.Load())
	}
	if installs.Load() == 0 || len(d.node.store.answers) == 0 {
		t.Fatal("nothing beside each other")
	}
	t.Logf("%d installs, %d answers", installs.Load(), len(d.node.store.answers))
}
