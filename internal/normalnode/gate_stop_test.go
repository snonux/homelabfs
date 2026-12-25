package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// rightOf is a right of node i under the installed authority.
func rightOf(t *testing.T, r *Replication, kind fence.Kind) *fence.Participant {
	t.Helper()
	p, err := r.roles.rights[r.hash].of(kind)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// harmless are the bodies that a stopped A may send: they say that there is no grant, or open a
// session.
func harmless(line string) bool {
	return strings.HasPrefix(line, "-> ") || strings.Contains(line, "RequestReply state 2") || strings.Contains(line, "RequestReply state 6") ||
		strings.Contains(line, "CancelReply state 1") || strings.Contains(line, "CancelReply state 3") ||
		strings.Contains(line, "SessionManifest") || strings.Contains(line, "SessionReady") || strings.Contains(line, "EarlierDataChecked")
}

// The right of A is stopped at every single frame that it writes and every message that it sends in
// a whole life in turn. The step that runs goes on to its end, and Drain waits for it; after that A
// writes nothing and sends nothing but denials. Every call ends: OK only if A published it, and
// Unavailable only if it has no slot. Reads get Unavailable. A new session does not lift the stop.
func TestAStoppedGateAtEveryPoint(t *testing.T) {
	total := 0
	for _, line := range func() []string { g := newGateLife(t, 9400, withRights); g.life(); return g.all() }() {
		if !strings.HasPrefix(line, "-> ") {
			total++
		}
	}
	if total < 45 {
		t.Fatalf("a life of %d lines", total)
	}
	for k := 1; k <= total; k++ {
		t.Run(fmt.Sprint(k), func(t *testing.T) {
			t.Parallel()
			g := newGateLife(t, 9400+uint64(k), withRights)
			right := rightOf(t, g.nodes[roleA].r, fence.SequencerGate)
			n, drained, at := 0, make(chan struct{}), 0
			var issued uint64
			var unknown error
			g.mu.Lock()
			g.each = func() {
				g.mu.Lock()
				defer g.mu.Unlock()
				if n++; n == k {
					right.Stop()
					go func() {
						if right.Drain(context.Background()) == nil {
							g.mu.Lock()
							at = len(g.lines)
							issued, unknown = right.Flusher().Flush(context.Background())
							g.mu.Unlock()
							close(drained)
						}
					}()
				}
			}
			g.mu.Unlock()
			g.life()
			select {
			case <-drained:
			case <-time.After(gcWait):
				t.Fatal("the right is never given back")
			}
			g.each, g.lose = nil, nil
			for range 2 { // C's origin sends again what is in doubt, and that ends its session
				g.away(roleC, g.ac)
				g.ac = g.net.open(roleA, roleC)
				g.net.settle()
			}
			g.try(roleC, "last")
			g.try(roleB, "last of B")
			for _, i := range []int{roleB, roleC} {
				g.clients[i].timeout = 50 * time.Millisecond // nobody answers
				if code := g.read(i); code != fsapi.Unavailable {
					t.Fatal("a read after the stop:", code)
				}
			}
			if err := g.nodes[roleA].r.SlotWait(); !errors.Is(err, ErrGateStopped) {
				t.Fatal("the status says", err)
			}
			g.judge(k, at)
			// The frontier that A said when its work had ended covers every grant, for ever.
			if again, err := right.Flusher().Flush(t.Context()); err != nil || unknown != nil || again != issued || issued != g.granted {
				t.Fatalf("stop at %d: the frontier is %d and then %d, %v, %v; a grant of %d was sent", k, issued, again, unknown, err, g.granted)
			}
		})
	}
}

func (g *gateLife) judge(k, at int) {
	t, all := g.t, g.all()
	fail := func(why string, args ...any) {
		t.Helper()
		t.Fatalf("stop at %d, drained at %d: %s\n%s", k, at, fmt.Sprintf(why, args...), strings.Join(all, "\n"))
	}
	for i, line := range all[at:] {
		// The answer of a read is made under the right and sent after it.
		if !harmless(line) && (i > 0 || !strings.Contains(line, "ReadReply")) {
			fail("%q after it", line)
		}
	}
	ok := 0
	for i, line := range all {
		switch code, _ := strings.CutPrefix(line, "-> create "); {
		case code == line:
		case code == "OK":
			ok++
		case i > at && code != fsapi.Unavailable.Error() && code != fsapi.IO.Error() && !strings.Contains(code, ErrNotReady.Error()) && code != fsapi.Exists.Error():
			fail("a write ended with %s", code)
		}
	}
	if uint64(ok) > g.published() {
		fail("%d writes are done, and A published %d slots", ok, g.published())
	}
	if last := all[len(all)-2:]; !slices.ContainsFunc(last, func(s string) bool { return s == "-> create "+fsapi.Unavailable.Error() }) {
		fail("the last writes: %v", last)
	}
	for _, c := range g.claims() {
		if c.Evidence != nil && !c.Evidence.NoEffect && strings.HasPrefix(c.Stage.Operations[0].Entries[0].After.Name, "last") {
			fail("a write after the stop has a slot")
		}
	}
}

// stoppedWorld is a life that ended, with the right of A stopped.
func stoppedWorld(t *testing.T, seed uint64, before func(*gateLife)) (*gateLife, func(what string)) {
	t.Helper()
	g := newGateLife(t, seed, withRights)
	g.try(roleC, "one")
	before(g)
	g.net.settle()
	right := rightOf(t, g.nodes[roleA].r, fence.SequencerGate)
	right.Stop()
	if err := right.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	n := len(g.all())
	return g, func(what string) {
		t.Helper()
		g.net.settle()
		all := g.all()
		for _, line := range all[n:] {
			if !harmless(line) {
				t.Fatalf("%s: a stopped A did %q", what, line)
			}
		}
		n = len(all)
	}
}

// Every path that begins a step of a stopped A, one by one: the table "Who asks A's stream".
func TestEveryCallerOfAStoppedA(t *testing.T) {
	g, nothing := stoppedWorld(t, 9500, func(g *gateLife) { g.fed(3) })
	a := g.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	ready := func(what string, want bool) {
		t.Helper()
		if a.SessionReady(g.ac) != want {
			t.Fatalf("%s: the session is READY: %v", what, !want)
		}
		if !want {
			g.ac = g.net.open(roleA, roleC)
		}
		nothing(what)
	}
	first := g.talks()[1]

	g.try(roleC, "new")
	if all := g.all(); all[len(all)-1] != "-> create "+fsapi.Unavailable.Error() {
		t.Fatal(all[len(all)-1])
	}
	ready("REQUEST", true)

	for _, i := range []int{roleB, roleC} {
		began := time.Now()
		if code := g.read(i); code != fsapi.Unavailable || time.Since(began) > 5*time.Second {
			t.Fatal("a read of", i, code, time.Since(began))
		}
	}
	if err := g.net.carriers[roleA].LastError(); !errors.Is(err, ErrGateStopped) {
		t.Fatal("A says of the read:", err)
	}
	ready("READ_REQUEST", true)

	g.clientWorld.again(first, true)
	ready("DURABLE of a published slot", false)

	if err := g.net.send(roleC, roleA, record.Cancel{Operation: id(98)}); err != nil {
		t.Fatal(err)
	}
	g.net.settle()
	if all := g.all(); !strings.Contains(all[len(all)-1], "CancelReply state 3") {
		t.Fatal("CANCEL of nothing:", all[len(all)-1])
	}
	ready("CANCEL", true)

	if err := cl.checkHolder(time.Now, time.Hour); err != nil {
		t.Fatal(err)
	}
	nothing("the sweep")
	if err := g.p.pass(t.Context()); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatal("a pass:", err)
	}
	// It gives up at the first look: a cut that waited says "no moment between two slots".
	if _, err := g.p.awaitCut(t.Context(), g.authority, cl); !errors.Is(err, ErrGateStopped) || strings.Contains(err.Error(), "no moment") {
		t.Fatal("a cut:", err)
	}
	if err := a.SnapshotCurrent(a.generation); !errors.Is(err, ErrSnapshotAuthority) || !errors.Is(err, ErrGateStopped) {
		t.Fatal(err)
	}
	if _, err := cl.serial.Place(t.Context(), func(uint64) ([]byte, error) { t.Error("encoded"); return nil, nil }); !errors.Is(err, ErrGateStopped) {
		t.Fatal("Place:", err)
	}
	nothing("the producer")
	// An operation that the ledger knows hears Stale and not "later", also without its claim.
	for op, code := range map[fsapi.UUID]fsapi.Errno{g.claims()[0].Stage.Operations[0].ID: fsapi.Stale, id(97): fsapi.Unavailable} {
		e, err := cl.denyStopped(t.Context(), sequencer.Request{Wire: record.Request{Operation: op}, Launch: g.nodes[roleC].launch}, ErrGateStopped)
		if err != nil || e.Kind != sequencer.Denied || e.Code != code {
			t.Fatalf("a request again: %+v, %v", e, err)
		}
	}
	nothing("a request again")
	// A's cut stays in the manifest: it says what was published.
	if c, err := a.roles.coverage(a.hash, true); err != nil || c.Selected == nil || c.Selected.Slot.Serial != 4 {
		t.Fatal(c, err)
	}
	// The end of a session still takes back what it left.
	cl.withdraw(g.ac)
	nothing("withdraw")
}

// A message of C's write with a grant finds A stopped: its session ends, C's client hears IO, and a
// CANCEL for it does not bring the grant again.
func TestAStoppedGateInsideASlot(t *testing.T) {
	g := newGateLife(t, 9510, withRights)
	right := rightOf(t, g.nodes[roleA].r, fence.SequencerGate)
	granted, cl := false, g.closureOfA()
	g.each = func() {
		if all := g.all(); len(all) > 0 && strings.HasSuffix(all[len(all)-1], "append record.NormalGrant at 1") && !granted {
			granted = true
			right.Stop() // the grant goes out: its step has the right
		}
	}
	r, err := g.create(roleC, "file")
	if err != nil {
		t.Fatal(err)
	}
	if code := g.code(r); code != fsapi.IO {
		t.Fatal("a write in doubt ended with", code)
	}
	g.net.settle()
	h, open := sequencer.Holder{}, false
	var operation fsapi.UUID
	_ = cl.serial.quiet(func() error {
		h, open = cl.machine.Holder()
		for _, c := range cl.view.Claims() {
			operation = c.Stage.Operations[0].ID
		}
		return nil
	})
	if !open || h.Launch != g.nodes[roleC].launch || g.nodes[roleA].r.SessionReady(g.ac) {
		t.Fatal("no open slot, or the session goes on", open, h)
	}
	n := len(g.all())
	header := record.ControlHeader{Sender: g.nodes[roleC].launch, Receiver: g.nodes[roleA].launch}
	if err := cl.cancel(t.Context(), header, record.Cancel{Operation: operation}); !errors.Is(err, ErrGateStopped) {
		t.Fatal("CANCEL of a granted write:", err)
	}
	// Nor is its REQUEST denied when it comes again: that would say that it has no effect.
	again := sequencer.Request{Wire: g.lastRequest(roleC), Launch: g.nodes[roleC].launch, Session: id(1)}
	if _, err := g.nodes[roleA].r.enqueue(t.Context(), cl, again); again.Wire.Operation != operation || !errors.Is(err, ErrGateStopped) {
		t.Fatal("REQUEST of a granted write:", err)
	}
	if all := g.all(); len(all) != n {
		t.Fatal("A sent", all[n:])
	}
}

// What waits behind a slot when the stop comes is denied by the next sweep, at once and not only
// when the slot is late. The end of a session takes its request back also on a stopped A, before
// any sweep; else it would wait there for good.
func TestAStoppedGateAnswersWhatWaits(t *testing.T) {
	for _, ends := range []bool{false, true} {
		c := newClientWorldLimited(t, 9520, ClientOptions{ReadTimeout: time.Second, HolderWait: time.Hour}, simLimits, withRights)
		c.lost(c.ac, 3) // C has a slot and says no more
		held, err := c.create(roleC, "held")
		if err != nil {
			t.Fatal(err)
		}
		cl := c.closureOfA()
		open := func() (open bool) {
			_ = cl.serial.quiet(func() error { _, open = cl.machine.Holder(); return nil })
			return open
		}
		c.until("a slot", open)
		n := c.net.requestsSent()
		behind, err := c.create(roleB, "behind")
		if err != nil {
			t.Fatal(err)
		}
		c.until("a REQUEST", func() bool { return c.net.requestsSent() > n })
		c.net.settle()
		operation := c.lastRequest(roleB).Operation
		waits := func() (waits bool) {
			_ = cl.serial.quiet(func() error { waits = cl.machine.InUse(operation); return nil })
			return waits
		}
		if !waits() {
			t.Fatal("it does not wait")
		}
		rightOf(t, c.nodes[roleA].r, fence.SequencerGate).Stop()
		if ends {
			c.away(roleB, c.net.b.sessions[[2]int{roleA, roleB}])
		} else if err := cl.checkHolder(time.Now, time.Hour); err != nil {
			t.Fatal(err)
		}
		if code := c.code(behind); code != fsapi.Unavailable && (!ends || code != fsapi.IO) {
			t.Fatal("what waited:", code)
		}
		c.until("A has it no more", func() bool { return !waits() })
		if !open() {
			t.Fatal("the slot is gone")
		}
		c.away(roleC, c.ac)
		if code := c.code(held); code != fsapi.IO {
			t.Fatal("the holder:", code)
		}
	}
}

// closedFloor closes the authority without a stop, as a promise does.
type closedFloor struct {
	openFloor
	closed *atomic.Bool
}

func (f closedFloor) Closed(record.NormalAuthority) error {
	if f.closed.Load() {
		return promise.ErrIncomplete
	}
	return nil
}

func TestAFloorStopsTheGateToo(t *testing.T) {
	g := newGateLife(t, 9530, withRights)
	var closed atomic.Bool
	p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: rightOf(t, g.nodes[roleA].r, fence.SequencerGate).Domain(), Predecessor: g.authority, Store: closedFloor{closed: &closed}})
	if err != nil {
		t.Fatal(err)
	}
	cl := g.closureOfA()
	if err := cl.serial.quiet(func() error { cl.serial.gate = p; return nil }); err != nil {
		t.Fatal(err)
	}
	g.try(roleC, "one")
	closed.Store(true)
	g.try(roleC, "two")
	if all := g.all(); g.published() != 1 || all[len(all)-1] != "-> create "+fsapi.Unavailable.Error() {
		t.Fatal(all[len(all)-1], g.published())
	}
	if err := g.nodes[roleA].r.SlotWait(); !errors.Is(err, ErrGateStopped) || !errors.Is(err, promise.ErrIncomplete) {
		t.Fatal(err)
	}
}

// A checkpoint whose cut was taken before the stop does not move the pointer, and the claims stay.
func TestAStoppedGateEndsAPass(t *testing.T) {
	for _, late := range []bool{false, true} {
		g := newGateLife(t, 9540, withRights)
		g.fed(3)
		right := rightOf(t, g.nodes[roleA].r, fence.SequencerGate)
		if late {
			r := g.prepared() // published and proven
			right.Stop()
			if err := g.finish(r); !errors.Is(err, ErrSnapshotAuthority) || len(g.live()) != 3 {
				t.Fatal("a retirement:", err, g.live())
			}
			continue
		}
		cl, ctx := g.closureOfA(), t.Context()
		a, _, generation, _ := g.p.r.installedAt()
		e, err := g.p.gather(ctx, a, generation)
		if err != nil {
			t.Fatal(err)
		}
		cut, err := g.p.awaitCut(ctx, a, cl)
		if err != nil || cut.Cut.Slot.Serial != 3 {
			t.Fatal(err)
		}
		_, err = barrier.ClosureCapturer{Publish: func(ctx context.Context, d record.Hash, m []byte) error {
			right.Stop()
			return e.Publish(ctx, d, m)
		}, View: func(ctx context.Context, _ record.UUID) (ckpt.View, ckpt.Meta, error) {
			return e.captureBeside(ctx, cut)
		}}.Capture(ctx, a.Closure)
		if !errors.Is(err, ErrGateStopped) || !errors.Is(err, ErrSnapshotAuthority) {
			t.Fatal("the pointer:", err)
		}
		if _, ok, err := e.store.Current(); ok || err != nil {
			t.Fatal("a checkpoint is there", err)
		}
	}
}

// A write by name ends with what a read of A says, without the origin (C48). While A serves, a name
// that is missing is NOT_FOUND, also at a node whose own right is stopped. After the stop of A there
// is no such answer: every one of them is Unavailable, and nothing was sent.
func TestAWriteByNameAfterTheStop(t *testing.T) {
	c := newClientWorldLimited(t, 9550, ClientOptions{ReadTimeout: gcWait}, simLimits, withRights)
	c.writes(roleC, "first")
	calls := func(name string) (out []fsapi.Errno) {
		root := c.rootOf(roleC)
		for _, q := range []fsapi.Command{{Operation: fsapi.Unlink}, {Operation: fsapi.Rmdir}, {Operation: fsapi.RenameOp, Destination: root, DestinationMount: root.Home, NewName: "new"}} {
			q.Parent, q.Name = root, name
			out = append(out, c.callsAs(roleC, fsapi.Cred{}, q).Code)
		}
		return out
	}
	none, no := fsapi.NotFound, fsapi.Unavailable
	c.choiceOf(roleC).Stop()
	if got := calls("missing"); !slices.Equal(got, []fsapi.Errno{none, none, none}) {
		t.Fatal(got)
	}
	// Only now a read has an end: before, each one was answered, on a loaded machine after more than that.
	c.clients[roleC].timeout = 100 * time.Millisecond
	rightOf(t, c.nodes[roleA].r, fence.SequencerGate).Stop()
	sent := c.net.requestsSent()
	for _, name := range []string{"missing", "first"} {
		if got := calls(name); !slices.Equal(got, []fsapi.Errno{no, no, no}) || c.net.requestsSent() != sent {
			t.Fatal(name, got)
		}
	}
}
