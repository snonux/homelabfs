package normalnode

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of r15 slice 4d-4c (bbcc224f), my own attacks. Report: REVIEW-r15-4d4c-look.md.

// P1 again, and now each time. If the release of a Machine's pins were two steps (drop what
// the Machine left; then mark it as gone), a step of the Machine between them would leave a
// pin for good. The window has no hook, but the mutex has a rule that opens it: a waiter
// that could not get a sync.Mutex for a millisecond is handed it at the next Unlock, before
// the goroutine that unlocks can take it again. So:
//
//   - the test has the lock of the stop, and a step of the Machine waits for it;
//   - the test unlocks and releases the pins at once, so the release gets the lock first;
//   - the release has very many pins to drop, which takes milliseconds: the step wakes,
//     finds the lock taken and asks for the hand-over;
//   - a release in two steps unlocks between them, the step gets the lock there and sets
//     its pin, and the mark comes too late for it.
//
// With the release in one step no order of the two leaves a pin, so this test cannot fail
// for a reason of timing. Against the two-step release (the code of 4d-4b put back, only
// to try this test) it failed in each of 30 runs, in every round, also under -race.
func TestLook4d4cAPinBetweenTheTwoStepsOfARelease(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		t.Skip("the step of the Machine needs a processor of its own while the release drops")
	}
	const many = 200000
	streams := make(map[record.UUID]record.OriginStream, many)
	first := make(map[record.UUID]uint64, many)
	for i := range many {
		var v record.UUID
		v[0] = 66
		binary.BigEndian.PutUint64(v[8:], uint64(i)+1)
		streams[v] = record.OriginStream{Volume: v, Origin: sim.UUID(66, "origin"), Journal: sim.UUID(66, "journal")}
		first[v] = 3
	}
	late := sim.UUID(66, "the volume of the step")
	lateStream := record.OriginStream{Volume: late, Origin: sim.UUID(66, "origin"), Journal: sim.UUID(66, "journal")}
	streams[late] = lateStream
	for round := range 3 {
		var stop CertificateStop
		set, release := stop.Stop(func(v record.UUID) record.OriginStream { return streams[v] })
		set(first)
		stop.mu.Lock()
		done := make(chan struct{})
		go func() {
			set(map[record.UUID]uint64{late: 7}) // a step of the Machine
			close(done)
		}()
		time.Sleep(20 * time.Millisecond) // the step waits, for longer than the mutex lets a waiter starve
		stop.mu.Unlock()
		release()
		<-done
		if pins := stop.pins(lateStream); len(pins) != 0 {
			t.Fatalf("round %d: a pin that was set between the steps of the release stayed: %+v", round, pins)
		}
		if n := len(stop.from); n != 0 {
			t.Fatalf("round %d: %d pins stayed behind the release", round, n)
		}
	}
}

// lookGarbage puts a file that is no frame into dir of the journals' disk.
func lookGarbage(t *testing.T, disk segment.Backend, dir, name string) {
	t.Helper()
	ctx := t.Context()
	at := ""
	for _, part := range strings.Split(dir, "/") {
		at = path.Join(at, part)
		if err := disk.Mkdir(ctx, at, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			t.Fatal(err)
		}
	}
	f, err := disk.Open(ctx, path.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(ctx, []byte("no frame of any journal"), 0); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Sync(ctx), f.Close()); err != nil {
		t.Fatal(err)
	}
}

// The log's proof that there is no history, beside what else may lie on the disk. An
// earlier journal of this epoch that does not open, and a name beside the journals that is
// none, refuse the chain: the log never takes what it cannot read for nothing.
//
// What the log does not see is an earlier epoch: its journals are in another directory, and
// a run that was written there is no history for the log of the next epoch. The look at the
// disk for earlier data sees it (CheckEarlierData), which only the client path asks for; the
// roles ask for the client path's room, not for its look. This world has the room and no
// planner, so no node was asked and runs begin.
func TestLook4d4cTheLogBesideWhatElseIsOnTheDisk(t *testing.T) {
	r := newRunWorld(t, 90)
	r.ready()
	if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	a, cl := r.nodes[roleA].r, r.closure()
	journals := a.roles.cfg.Journals.(*SharedJournals)
	if a.roles.cfg.planner != nil || a.roles.cfg.room == nil || a.FirstWriteWait() != nil || cl.runs.firstWait() != nil {
		t.Fatal("this world has the client path's look, or no room")
	}
	own := cl.serial.Stream()
	next := sim.UUID(90, "the journal of the next lifetime")

	// The next epoch on the same disk: no earlier journal, an empty log, and the disk says no.
	later := r.authority
	later.Volumes = slices.Clone(later.Volumes)
	later.Volumes[0].Epoch++
	earlier, err := journals.Earlier(t.Context(), later, a.local.Node, next)
	if err != nil || len(earlier) != 0 {
		t.Fatalf("the journals of an earlier epoch for the next one: %d, %v", len(earlier), err)
	}
	if empty, err := (runLog{own: emptySource(t, originStream(later, a.local.Node, next))}).Empty(); err != nil || !empty {
		t.Fatalf("the log of the next epoch: %v, %v", empty, err)
	}
	if err := CheckEarlierData(t.Context(), journals.backend, later); !errors.Is(err, ErrEarlierData) {
		t.Fatalf("the look at the disk for the next epoch: %v", err)
	}

	// This epoch, the next lifetime: the run is found.
	earlier, err = journals.Earlier(t.Context(), r.authority, a.local.Node, next)
	if err != nil || len(earlier) != 1 {
		t.Fatalf("the earlier journals of this epoch: %d, %v", len(earlier), err)
	}
	if empty, err := (runLog{own: emptySource(t, originStream(r.authority, a.local.Node, next)), earlier: []*segment.OriginSource{earlier[0].OriginSource}}).Empty(); err != nil || empty {
		t.Fatalf("a run in the earlier journal: %v, %v", empty, err)
	}

	// A journal beside them that does not open, and a name that is no journal.
	restart := &roleState{cfg: a.roles.cfg, local: a.roles.local}
	restart.cfg.Journal = next
	streams := path.Dir(segment.OriginDirectory(own))
	broken := sim.UUID(90, "a journal that does not open")
	lookGarbage(t, journals.backend, path.Join(streams, broken.String()), "s00000000000000000001.hfsn")
	if _, err := restart.newChain(r.authority, nil, fsservice.TransactionConfig{}); err == nil || !strings.Contains(err.Error(), broken.String()) {
		t.Fatalf("a chain beside an earlier journal that does not open: %v", err)
	}
	other := &roleState{cfg: a.roles.cfg, local: a.roles.local}
	other.cfg.Journal = broken // the lifetime that owns the broken one does not look at it
	lookGarbage(t, journals.backend, path.Join(streams, "not-a-journal"), "x")
	if _, err := other.newChain(r.authority, nil, fsservice.TransactionConfig{}); err == nil || !strings.Contains(err.Error(), "not a journal stream") {
		t.Fatalf("a chain beside a name that is no journal: %v", err)
	}
}

// The handle that names the holder of the service's lock (sequencer.Held) names whoever has
// that lock now, not the one who calls. So a call through it from a second goroutine is
// taken while the service has the lock, and refused at any other time: after the lock, and
// beside a Sequence of somebody else. The Ledger cannot tell the two goroutines apart; that
// each call of the service comes under its lock is the service's own rule.
func TestLook4d4cTheHandleInASecondGoroutine(t *testing.T) {
	r := newRunWorld(t, 91)
	r.ready()
	cl := r.closure()
	ledger := cl.serial.Ledger()
	lock := &streamLock{s: cl.serial}
	try := func() error { return ledger.Install(lock.context(), record.NormalRef{}, []byte("no frame")) }
	if err := try(); !lookTokenRefused(err) {
		t.Fatalf("nobody has the lock: %v", err)
	}
	has, leave, left := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() { // the service
		lock.Lock()
		close(has)
		<-leave
		lock.Unlock()
		close(left)
	}()
	<-has
	second := try() // this goroutine does not have the lock
	close(leave)
	<-left
	if second == nil || lookTokenRefused(second) {
		t.Fatalf("through the handle, beside the service's lock: %v", second)
	}
	if err := try(); !lookTokenRefused(err) {
		t.Fatalf("after the lock: %v", err)
	}
	_ = cl.serial.Sequence(t.Context(), func(context.Context) error {
		if err := try(); !lookTokenRefused(err) {
			t.Errorf("beside a Sequence of somebody else: %v", err)
		}
		return nil
	})
}

// An install of another authority behind each number of frames between A and B of a run.
// The one who asked gets an answer each time. COMMITTED only if A's view showed the rename
// before the role went; REJECTED only if the run wrote nothing into A's journal. A request
// behind the release is never COMMITTED. (A rename that A's view showed already may still be
// answered INDETERMINATE, if the role went before the answer: that is no wrong answer.)
func TestLook4d4cAnInstallThatEndsARunAtEachFrame(t *testing.T) {
	states := map[string]int{}
	for cut := 0; ; cut++ {
		r := newRunWorld(t, 92)
		r.ready()
		a, cl := r.nodes[roleA].r, r.closure()
		var mu sync.Mutex
		passed, lost := 0, 0
		r.net.lose = func(f transport.Frame) bool {
			if !r.lookBetweenAB(f) {
				return false
			}
			mu.Lock()
			defer mu.Unlock()
			if passed < cut {
				passed++
				return false
			}
			lost++
			return true
		}
		before := cl.serial.Next()
		c := r.rename(1, "one", "two")
		for seen, quiet := -1, 0; quiet < 2; { // until the run is over, or nothing goes any more
			cl.drive(t.Context())
			r.net.settle()
			mu.Lock()
			now := passed + lost
			mu.Unlock()
			select {
			case <-c.Done():
				quiet = 2
			default:
				if now == seen {
					quiet++
				} else {
					seen, quiet = now, 0
				}
			}
		}
		shown, wrote := "(the view is shut for the barrier)", cl.serial.Next() != before
		if o, err := cl.view.Begin(t.Context()); err == nil {
			_ = o.Close()
			shown = r.names()
		} else if !errors.Is(err, fsapi.Busy) {
			t.Fatal(err)
		}
		next := r.authority
		next.RegistryRevision++
		installed := make(chan error, 1)
		go func() { installed <- a.Install(next) }()
		select {
		case <-installed:
		case <-time.After(time.Minute):
			t.Fatalf("cut %d: the install waits for ever", cut)
		}
		r.net.settle()
		mu.Lock()
		wasLost := lost
		mu.Unlock()
		late := lookRenameOn(r, cl, 2, "one", "three")
		for name, q := range map[string]*fsapi.Completion[fsapi.TransactionOutcome]{"the run": c, "a request behind the release": late} {
			select {
			case <-q.Done():
			case <-time.After(time.Minute):
				t.Fatalf("cut %d: %s has no answer", cut, name)
			}
			out, err := q.Wait(t.Context())
			if err != nil {
				t.Fatalf("cut %d: %s: %v", cut, name, err)
			}
			switch {
			case out.State == fsapi.Committed && (q == late || shown != "two"):
				t.Fatalf("cut %d: %s is COMMITTED, and A's view showed %q before the role went", cut, name, shown)
			case out.State == fsapi.Rejected && q == c && wrote:
				t.Fatalf("cut %d: the run is REJECTED, and it wrote into A's journal: %+v", cut, out)
			}
			if q == c {
				states[fmt.Sprintf("%v, wrote %v, shown %q", out.State, wrote, shown)]++
			}
		}
		if wasLost == 0 {
			t.Logf("%d cuts: %v", cut, states)
			break
		}
	}
}

// lookDomain is a cache domain whose barrier the test steers.
type lookDomain struct {
	mu      sync.Mutex
	calls   int
	answer  func(ctx context.Context, call int) (record.Hash, error)
	checked int
}

func (d *lookDomain) Hold(ctx context.Context, _ fsservice.TransactionChange) (record.Hash, error) {
	d.mu.Lock()
	d.calls++
	call, answer := d.calls, d.answer
	d.mu.Unlock()
	return answer(ctx, call)
}

func (d *lookDomain) heldFor(_ context.Context, _ record.TxnID, evidence record.Hash) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.checked++
	if evidence != evidenceOfHold {
		return fsapi.Stale
	}
	return nil
}

func (d *lookDomain) held() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

func lookDomainWorld(t *testing.T, seed uint64, d *lookDomain) *runWorld {
	t.Helper()
	r := newRunWorldWith(t, seed, func(_ int, c *RoleConfig) {
		c.Committed = withFile{c.Committed}
		c.runs.domains = []runDomain{{RunDomain: RunDomain{Domain: logicalview.Domain{ID: sim.UUID(seed, "domain"), Session: sim.UUID(seed, "domain/session")}, Clean: func() error { return nil }}, Barrier: d, Held: d.heldFor}}
	})
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	if out := r.register(); out.State != fsapi.SessionReady {
		t.Fatalf("%+v", out)
	}
	return r
}

// lookUntil drives A until done says so.
func lookUntil(r *runWorld, what string, done func() bool) {
	r.t.Helper()
	cl := r.closure()
	for deadline := time.Now().Add(gcWait); !done(); {
		if time.Now().After(deadline) {
			r.t.Fatalf("never: %s", what)
		}
		if err := cl.checkHolder(time.Now, time.Hour); err != nil {
			r.t.Fatal(err)
		}
		r.net.settle()
	}
}

// A cache domain whose barrier fails, in a transaction whose COMMIT is decided. The one who
// asked hears PENDING, never REJECTED or ABORTED, the view shows nothing of it, and the
// same request asked again holds the barrier again and commits.
func TestLook4d4cABarrierThatFails(t *testing.T) {
	d := &lookDomain{answer: func(_ context.Context, call int) (record.Hash, error) {
		if call == 1 {
			return record.Hash{}, errors.New("the front end did not stop")
		}
		return evidenceOfHold, nil
	}}
	r := lookDomainWorld(t, 93, d)
	out := answered(r, r.rename(1, "one", "two"))
	if out.State != fsapi.Pending || d.held() != 1 {
		t.Fatalf("behind a barrier that failed: %+v, held %d times", out, d.held())
	}
	if o, err := r.closure().view.Begin(t.Context()); err == nil {
		_ = o.Close()
		t.Fatal("the view takes a reader while the committed transaction is not shown")
	}
	if out = answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed || r.names() != "two" || d.held() != 2 {
		t.Fatalf("asked again: %+v, %s, held %d times", out, r.names(), d.held())
	}
}

// A cache domain whose barrier says something that its proof does not take. The committed
// transaction is never shown on that word: no COMMITTED, and the view shows nothing of it.
func TestLook4d4cABarrierWhoseWordIsNotProved(t *testing.T) {
	d := &lookDomain{answer: func(context.Context, int) (record.Hash, error) {
		return record.Hash{9}, nil
	}}
	r := lookDomainWorld(t, 94, d)
	cl := r.closure()
	c := r.rename(1, "one", "two")
	lookUntil(r, "the barrier's word", func() bool { return d.held() > 0 })
	for range 20 {
		if err := cl.checkHolder(time.Now, time.Hour); err != nil {
			t.Fatal(err)
		}
		r.net.settle()
	}
	select {
	case <-c.Done():
		out, err := c.Wait(t.Context())
		if err != nil || out.State == fsapi.Committed || out.State == fsapi.Rejected || out.State == fsapi.Aborted {
			t.Fatalf("on a word that is not proved: %+v, %v", out, err)
		}
		t.Logf("the one who asked hears state %v; the service: %v", out.State, cl.runs.service.Err())
	default:
		t.Logf("the one who asked waits; the service: %v", cl.runs.service.Err())
	}
	if o, err := cl.view.Begin(t.Context()); err == nil {
		_ = o.Close()
		if got := r.names(); got != "one" {
			t.Fatalf("the view shows %q on a word that is not proved", got)
		}
	}
	d.mu.Lock()
	t.Logf("the barrier was held %d times, its word checked %d times", d.calls, d.checked)
	d.mu.Unlock()
}

// A cache domain whose barrier does not end with its context, against the rule
// (fsservice.TransactionBarrier). An install of another authority then waits with the lock
// of the Replication for as long as the domain is silent, and nothing bounds that. When the
// domain answers at last, and with a good word, the install ends, the one who asked hears
// INDETERMINATE, and nothing is shown or written on that late word.
func TestLook4d4cAnInstallBesideABarrierThatIgnoresItsContext(t *testing.T) {
	in, answer := make(chan struct{}), make(chan struct{})
	d := &lookDomain{answer: func(context.Context, int) (record.Hash, error) {
		close(in)
		<-answer
		return evidenceOfHold, nil
	}}
	r := lookDomainWorld(t, 95, d)
	a, cl := r.nodes[roleA].r, r.closure()
	c := r.rename(1, "one", "two")
	lookUntil(r, "the barrier", func() bool {
		select {
		case <-in:
			return true
		default:
			return false
		}
	})
	next := r.authority
	next.RegistryRevision++
	installed := make(chan error, 1)
	go func() { installed <- a.Install(next) }()
	looked := make(chan struct{})
	time.Sleep(50 * time.Millisecond)                               // the install has its locks
	go func() { _ = a.SessionReady(fsapi.UUID{}); close(looked) }() // anything that needs the Replication's lock
	select {
	case <-installed:
		t.Fatal("the install did not wait for the barrier's goroutine")
	case <-looked:
		t.Log("the Replication's lock was free while the install waited")
	case <-time.After(300 * time.Millisecond):
		t.Log("the install waits for the silent domain, and with it everything that needs the Replication's lock")
	}
	select {
	case <-c.Done(): // the service is closed before it waits for its goroutine
	case <-time.After(time.Minute):
		t.Fatal("the one who asked waits for the silent domain too")
	}
	before := cl.serial.Next()
	close(answer)
	select {
	case <-installed:
	case <-time.After(time.Minute):
		t.Fatal("the install waits for ever behind the domain's answer")
	}
	<-looked
	out, err := c.Wait(t.Context())
	if err != nil || out.State != fsapi.Indeterminate {
		t.Fatalf("%+v, %v", out, err)
	}
	if cl.serial.Next() != before || a.order.end.Load() == cl.runs.end {
		t.Fatalf("on the late word the stream moved from %d to %d, or the End stayed", before, cl.serial.Next())
	}
}
