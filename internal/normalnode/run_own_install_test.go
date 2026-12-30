package normalnode

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// These are the tests of A1 and H1 of the review of 4d-4g part 2
// (docs/spec/Transactions/08-one-order-own-writes.md, item 6).

// installAgain installs the same authority on A a second time and opens A's sessions again.
func (r *runWorld) installAgain(t *testing.T) {
	t.Helper()
	a := r.nodes[roleA].r
	if err := a.Install(r.authority); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	a.selfChecked(a.hash)
	for _, role := range []int{roleB, roleC} {
		if err := a.peerChecked(r.net.open(roleA, role), earlierRuleClients|earlierRulePhaseSlots); err != nil {
			t.Fatal(err)
		}
	}
	r.net.settle()
}

// A1: a second install of the same authority on A, behind each number of frames between A
// and B of an own write. The slot does not stay open: the write that began before has its
// reply and is shown, or it has no grant and is not shown; the next own write and a write
// of C go through; and A names no wait for a new start. Before, the install built a new
// origin, the slot stayed open for good, and A granted nothing more to anybody.
func TestASecondInstallOnAInTheMiddleOfAnOwnWriteEndsIt(t *testing.T) {
	t.Parallel()
	for cut := 0; ; cut++ {
		r := newRunWorldWith(t, 181, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
		r.readyChecked()
		_, lost := r.cutAfter(cut)
		w := r.asks("own")
		wasLost := lost()
		r.net.lose.set(nil)
		r.installAgain(t)
		a := r.nodes[roleA].r
		switch s := w.status(); {
		case s.State == origin.Replied && r.shows("own"):
		case s.Grant == nil && !r.shows("own"):
		default:
			t.Fatalf("cut %d: behind the install the write is %+v, shown %v, its origin says %v; carriers %v, %v", cut, s, r.shows("own"),
				w.origin.Blocked(), r.net.carriers[roleA].LastError(), r.net.carriers[roleB].LastError())
		}
		if err := a.RestartWait(); err != nil {
			t.Fatalf("cut %d: A names a wait: %v", cut, err)
		}
		if err := r.published(r.asks("next"), "next"); err != nil {
			t.Fatalf("cut %d: the next own write: %v", cut, err)
		}
		r.create("of C")
		if !r.shows("of C") {
			t.Fatalf("cut %d: a write of C is not shown", cut)
		}
		r.carriersWell()
		if wasLost == 0 {
			if cut < 6 {
				t.Fatalf("only %d cuts go through an own write", cut)
			}
			return
		}
	}
}

// staleOwn hands a control message of the session before to A's worker behind a new session
// of A's origin with B, and returns the session of now.
func (r *runWorld) staleOwn(t *testing.T, payload any) record.UUID {
	t.Helper()
	a := r.nodes[roleA].r
	old, err := a.ownHeader()
	if err != nil {
		t.Fatal(err)
	}
	r.reopen()
	now, err := a.ownHeader()
	if err != nil || now.Session == old.Session {
		t.Fatalf("A's origin is not bound to the next session: %v", err)
	}
	stale := record.NormalControl{Header: old, Payload: payload}
	if err := r.net.carriers[roleA].handOver(ownMessage{control: &stale}); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	return now.Session
}

func (r *runWorld) sessionReady(id record.UUID) bool {
	a := r.nodes[roleA].r
	a.mu.Lock()
	defer a.mu.Unlock()
	s, open := a.sessions[id]
	return open && s.ready
}

// H1: a handed-over control message of a session that ended is dropped. It ends no session:
// its own has ended, and the one of now did nothing. Before, it ended the session of now.
func TestAHandedOverControlOfAnEndedSessionEndsNoSession(t *testing.T) {
	for _, payload := range []any{record.Published{}, record.CancelReply{}, record.RequestReply{}} {
		t.Run(fmt.Sprintf("%T", payload), func(t *testing.T) {
			r := newRunWorldWith(t, 182, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
			r.readyChecked()
			if err := r.published(r.asks("own"), "own"); err != nil {
				t.Fatal(err)
			}
			now := r.staleOwn(t, payload)
			if !r.sessionReady(now) {
				t.Fatalf("a message of the ended session ended the new one: %v", r.net.carriers[roleA].LastError())
			}
			r.carriersWell()
			if err := r.published(r.asks("next"), "next"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// H1: a grant or a certificate that A handed to itself belongs to the session in which it
// was handed over. Behind the end of that session it is dropped: it is not taken under the
// next session, and it ends none. Before, such a frame carried no session and was taken
// under the one of now. The frames are the grant and the certificate of a write that was
// published, which the origin would refuse by a failed step if it were given them.
func TestAHandedOverFrameOfAnEndedSessionIsDropped(t *testing.T) {
	r := newRunWorldWith(t, 183, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
	r.readyChecked()
	a, carrier := r.nodes[roleA].r, r.net.carriers[roleA]
	old, err := a.ownHeader()
	if err != nil {
		t.Fatal(err)
	}
	if err := carrier.dataTo(t.Context(), a.local, []byte("a frame that is no frame")); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	if r.sessionReady(old.Session) || carrier.LastError() == nil {
		t.Fatal("a frame of the session of now that is no frame did not end that session: the test proves nothing")
	}
	r.net.open(roleA, roleB)
	r.net.settle()
	now, err := a.ownHeader()
	if err != nil || now.Session == old.Session {
		t.Fatalf("A's origin is not bound to the next session: %v", err)
	}
	before := carrier.LastError()
	if err := carrier.handOver(ownMessage{data: []byte("a frame that is no frame"), header: old}); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	if !r.sessionReady(now.Session) || !errors.Is(carrier.LastError(), before) {
		t.Fatalf("a frame of the ended session ended the new one: %v", carrier.LastError())
	}
	if err := r.published(r.asks("next"), "next"); err != nil {
		t.Fatal(err)
	}
}

// RestartWait names an own slot that nobody in this process can end, and nothing before: a
// slot that is open while its origin is well or away is no such wait. The origin is gated
// by hand here, for no path known leads there.
func TestRestartWaitNamesAnOwnSlotThatNobodyCanEnd(t *testing.T) {
	r := newRunWorldWith(t, 184, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
	r.readyChecked()
	a := r.nodes[roleA].r
	look := func() error {
		cl, err := a.roles.closureFor(a.hash)
		if err != nil {
			t.Fatal(err)
		}
		if err := cl.checkHolder(time.Now, time.Hour); err != nil {
			t.Fatal(err)
		}
		return a.RestartWait()
	}
	if err := look(); err != nil {
		t.Fatalf("with no slot open: %v", err)
	}
	r.net.lose.set(func(f transport.Frame) bool { return r.lookBetweenAB(f) })
	w := r.asks("own")
	if s := w.status(); s.Grant == nil || s.State == origin.Replied {
		t.Fatalf("the write is %+v", s)
	}
	if err := look(); err != nil {
		t.Fatalf("with the slot open and its origin well: %v", err)
	}
	id := r.net.b.sessions[[2]int{roleA, roleB}]
	a.CloseSession(id)
	r.net.settle()
	if err := look(); err != nil {
		t.Fatalf("with the slot open and its origin away: %v", err)
	}
	w.origin.Revoke(errors.New("gated by the test"))
	err := look()
	var wait *ownWait
	if !errors.As(err, &wait) || !errors.Is(err, errHeld) || wait.slot.Serial == 0 || wait.authority != a.hash {
		t.Fatalf("with the origin gated for good: %v", err)
	}
	if !strings.Contains(err.Error(), "WAITING(restart)") || !strings.Contains(err.Error(), "gated by the test") {
		t.Fatalf("the wait does not say what to do, or why: %v", err)
	} // The same slot, held by another node: its origin is not A's, and A's own origin has
	// nothing that ends it.
	cl, _ := a.roles.closureFor(a.hash)
	cl.hold.open.Store(&sequencer.Holder{Slot: wait.slot, Launch: r.nodes[roleC].launch})
	if err := a.RestartWait(); err != nil {
		t.Fatalf("with a slot of C open: %v", err)
	}
}

// Only A's own origin is kept over a second install of the same authority, with A's
// closure. The origin of another node is released and built anew, as before.
func TestASecondInstallBuildsTheOriginOfAnotherNodeAnew(t *testing.T) {
	r := newRunWorldWith(t, 185, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
	r.readyChecked()
	b := r.nodes[roleB].r
	before, err := b.roles.originFor(b.hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Install(r.authority); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	if blocked := before.Blocked(); blocked == nil || errors.Is(blocked, origin.ErrAway) {
		t.Fatalf("behind a second install on B its origin is not released: %v", blocked)
	}
	if after, err := b.roles.originFor(b.hash); err == nil && after == before {
		t.Fatal("B kept its origin over the install")
	}
	a := r.nodes[roleA].r
	kept, err := a.roles.originFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	r.installAgain(t)
	if after, err := a.roles.originFor(a.hash); err != nil || after != kept {
		t.Fatalf("A did not keep its own origin over the install: %v", err)
	}
}

// heldAcceptance asks A's own origin for an own write and holds B's acceptance of phase
// back, which it returns.
func (r *runWorld) heldAcceptance(t *testing.T, phase uint8) (ownAsk, []byte) {
	t.Helper()
	w, f := r.heldEnvelope(t, phase)
	return w, f.Body
}

// heldEnvelope is heldAcceptance with the whole envelope, for A's carrier (Deliver).
func (r *runWorld) heldEnvelope(t *testing.T, phase uint8) (ownAsk, transport.Frame) {
	t.Helper()
	var mu sync.Mutex
	var held transport.Frame
	b := r.nodes[roleB].launch
	r.net.lose.set(func(f transport.Frame) bool {
		rec, err := record.DecodeNormal(f.Body)
		if !r.lookBetweenAB(f) || err != nil || rec.Creator != b {
			return false
		}
		a, ok := rec.Payload.(record.MemoryAcceptance)
		if !ok || uint8(a.Phase) != phase {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		held = f
		return true
	})
	w := r.asks("own")
	r.net.lose.set(nil)
	mu.Lock()
	defer mu.Unlock()
	if held.Body == nil {
		t.Fatalf("B sent no acceptance of phase %d; the origin is %+v", phase, w.status())
	}
	return w, held
}

// G1: a stopped A answers nothing to B's acceptance of an own write and keeps the session,
// as a stopped B does: no error ends the session over which B copies A's stream. And
// nothing waits for ever: a takeover stops both rights of A, the one who waits at A's
// origin hears that the right to choose is stopped, and A names the slot (RestartWait).
// Before, the stop came back as an error and ended the session with B, each time anew.
//
// Since K2 the stop itself starts the sweep, which stops A's own origin too. The acceptance
// can come before that or after it, so each case is asked in both orders.
func TestAStoppedAKeepsTheSessionWithB(t *testing.T) {
	for _, phase := range []uint8{1, acceptedChoice, acceptedResult} {
		for _, kinds := range [][]fence.Kind{{fence.SequencerGate}, ofA} {
			for _, swept := range []bool{false, true} {
				t.Run(fmt.Sprintf("phase %d, %d rights stopped, swept %v", phase, len(kinds), swept), func(t *testing.T) {
					stoppedAGetsAnAcceptance(t, phase, kinds, swept)
				})
			}
		}
	}
}

// stoppedAGetsAnAcceptance is one case of TestAStoppedAKeepsTheSessionWithB: B's acceptance of
// phase comes to an A whose rights of these kinds are stopped, after the sweep or before it.
func stoppedAGetsAnAcceptance(t *testing.T, phase uint8, kinds []fence.Kind, swept bool) {
	r := newRunWorldWith(t, 186, func(_ int, c *RoleConfig) { withRunRights(c) })
	r.ready()
	w, frame := r.heldAcceptance(t, phase)
	a := r.nodes[roleA].r
	session := r.net.b.sessions[[2]int{roleA, roleB}]
	sweepDone := r.orderTheSweep(swept)
	stopAll(t, a, kinds...)
	sweepDone(t)
	sent := r.data()
	if err := a.Data(t.Context(), r.net.b.header(roleB, roleA), frame); err != nil {
		t.Fatalf("a stopped A answers B's acceptance with an error, which ends the session: %v", err)
	}
	r.net.settle()
	// With its right to choose, and before the sweep, A's origin still writes its choice behind
	// B's PREPARED_ACCEPT and sends it; that is the origin's step and not the sequencer's.
	want := 0
	if phase == 1 && len(kinds) == 1 && !swept {
		want = 1
	}
	if toB, _ := sent(); len(toB) != want || !r.sessionReady(session) {
		t.Fatalf("a stopped A sent B %d frames, not %d; the session lives: %v", len(toB), want, r.sessionReady(session))
	}
	r.carriersWell()
	if r.shows("own") || w.status().State == origin.Replied {
		t.Fatalf("a stopped A published: shown %v, the origin is %v", r.shows("own"), w.status().State)
	}
	stopAll(t, a, ofA...) // a takeover stops both
	r.nobodyWaitsAtA(t, w)
}

// orderTheSweep takes the sweep that a stop of A's rights starts (K2) out of the race with what
// the test does next: with run it is waited for by the function that comes back, else it does not run.
func (r *runWorld) orderTheSweep(run bool) func(*testing.T) {
	runs := r.closure().runs
	sweep, done := runs.sweep, make(chan struct{})
	var once sync.Once
	runs.sweep = func() { // the watcher reads it only behind the stop, so this is no race
		if run {
			sweep()
			once.Do(func() { close(done) })
		}
	}
	return func(t *testing.T) {
		t.Helper()
		if !run {
			return
		}
		select {
		case <-done:
		case <-time.After(gcWait):
			t.Fatal("the stop started no sweep")
		}
	}
}

// nobodyWaitsAtA: who waits for w at A's origin hears that it is stopped, and A names the slot that nobody ends.
func (r *runWorld) nobodyWaitsAtA(t *testing.T, w ownAsk) {
	t.Helper()
	a := r.nodes[roleA].r
	ctx, cancel := context.WithTimeout(t.Context(), gcWait)
	defer cancel()
	if _, err := w.origin.Wait(ctx, w.operation); !errors.Is(err, origin.ErrStopped) {
		t.Fatalf("who waits at A's origin hears: %v", err)
	}
	cl, _ := a.roles.closureFor(a.hash)
	if err := cl.checkHolder(time.Now, time.Hour); err != nil {
		t.Fatal(err)
	}
	var wait *ownWait
	if err := a.RestartWait(); !errors.As(err, &wait) {
		t.Fatalf("A does not name the slot that nobody ends: %v", err)
	}
}

// K1: a stop of A's right as the sequencer alone, behind each number of frames of an own
// write. A right does not come back, so nobody here ends a slot that is open then. At A's
// next look at the holder: with an own slot open A names it (RestartWait), and who waits
// at A's origin hears that it is stopped; with none open A names nothing, and the write has
// its reply or was never granted. Before, the client waited on and nothing named the slot
// until the right to choose was stopped too.
func TestAStopOfTheSequencerAloneNamesTheSlotAndEndsTheWait(t *testing.T) {
	t.Parallel()
	named := 0
	for cut := 0; ; cut++ {
		r := newRunWorldWith(t, 187, func(_ int, c *RoleConfig) { withRunRights(c); c.planner = resumingPlanner })
		r.readyChecked()
		_, lost := r.cutAfter(cut)
		w := r.asks("own")
		wasLost := lost()
		r.net.lose.set(nil)
		a := r.nodes[roleA].r
		stopAll(t, a, fence.SequencerGate)
		r.net.settle()
		if err := a.checkSlotHolder(time.Now, time.Hour); err != nil {
			t.Fatalf("cut %d: the look at the holder: %v", cut, err)
		}
		_, open := r.closure().machine.Holder()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second) // a wait that ends does so at once
		_, werr := w.origin.Wait(ctx, w.operation)
		cancel()
		var wait *ownWait
		isNamed := errors.As(a.RestartWait(), &wait)
		s := w.status()
		switch {
		case open && (!isNamed || !errors.Is(werr, origin.ErrStopped)):
			t.Fatalf("cut %d: an own slot is open at a stopped sequencer; A names it: %v (%v); who waits hears: %v", cut, isNamed, a.RestartWait(), werr)
		case !open && (isNamed || errors.Is(werr, context.DeadlineExceeded)):
			t.Fatalf("cut %d: no slot is open; A names one: %v; who waits hears: %v; the write is %+v", cut, isNamed, werr, s)
		case !open && s.State != origin.Replied && s.Grant != nil && !errors.Is(werr, origin.ErrStopped):
			t.Fatalf("cut %d: no slot is open and the write is %+v: %v", cut, s, werr)
		}
		if open {
			named++
		}
		r.carriersWell()
		if wasLost == 0 {
			if named < 3 {
				t.Fatalf("%d cuts, and only %d of them leave an own slot open", cut+1, named)
			}
			return
		}
	}
}

// K2: the same at an A with runs and without the client path, where nothing looks at the
// holder by the clock. The stop of the sequencer's right itself sweeps: with an own slot open
// A names it, and who waits at A's origin hears that it is stopped, without any look.
func TestAStopOfTheSequencerAloneWithoutTheClientPath(t *testing.T) {
	t.Parallel()
	named := 0
	for cut := 0; ; cut++ {
		r := newRunWorldWith(t, 189, func(_ int, c *RoleConfig) { withRunRights(c) })
		r.readyChecked()
		_, lost := r.cutAfter(cut)
		w := r.asks("own")
		wasLost := lost()
		r.net.lose.set(nil)
		a := r.nodes[roleA].r
		if a.resumes() {
			t.Fatal("this world has the client path")
		}
		stopAll(t, a, fence.SequencerGate)
		r.net.settle()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		_, werr := w.origin.Wait(ctx, w.operation)
		cancel()
		_, open := r.closure().machine.Holder()
		var wait *ownWait
		isNamed := errors.As(a.RestartWait(), &wait)
		switch {
		case open && (!isNamed || !errors.Is(werr, origin.ErrStopped)):
			t.Fatalf("cut %d: an own slot is open at a stopped sequencer; A names it: %v (%v); who waits hears: %v", cut, isNamed, a.RestartWait(), werr)
		case !open && (isNamed || errors.Is(werr, context.DeadlineExceeded)):
			t.Fatalf("cut %d: no slot is open; A names one: %v; who waits hears: %v; the write is %+v", cut, isNamed, werr, w.status())
		}
		if open {
			named++
		}
		r.carriersWell()
		if wasLost == 0 {
			if named < 3 {
				t.Fatalf("%d cuts, and only %d of them leave an own slot open", cut+1, named)
			}
			return
		}
	}
}

// K3 of the review of slice 3b: the sweep that a stopped right starts has nobody who hears
// its error at an A without the client path, where no look by the clock follows. The error
// is kept and RestartWait tells it, where A's other waits are told, until a sweep ends well.
func TestTheErrorOfTheSweepOfAStoppedAIsTold(t *testing.T) {
	r := newRunWorldWith(t, 191, func(_ int, c *RoleConfig) { withRunRights(c) })
	r.readyChecked()
	a := r.nodes[roleA].r
	if a.resumes() || a.RestartWait() != nil {
		t.Fatalf("this world has the client path: %v; A waits: %v", a.resumes(), a.RestartWait())
	}
	failed := errors.New("the disk said no")
	cl := r.closure()
	cl.runs.swept(failed)
	if err := a.RestartWait(); !errors.Is(err, failed) || !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "WAITING(sequencer-gate)") {
		t.Fatalf("behind a sweep that failed A says: %v", err)
	}
	cl.runs.swept(nil)
	if err := a.RestartWait(); err != nil {
		t.Fatalf("behind a sweep that ended well A says: %v", err)
	}
	stopAll(t, a, fence.SequencerGate) // the real sweep, which ends well here
	r.net.settle()
	if err := a.RestartWait(); errors.Is(err, failed) || err != nil && strings.Contains(err.Error(), "the sweep") {
		t.Fatalf("behind the real sweep A says: %v", err)
	}
}
