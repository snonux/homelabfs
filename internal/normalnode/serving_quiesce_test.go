package normalnode

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/placement"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// The stop of new grants at A before a move (docs/spec/Takeover/17-moving-a-replica.md, "What I6
// stops"; conditions N1 and N7).

// quiesce asks A as the attempt of a move does.
func (g *gateLife) quiesce() (placement.Quiesced, error) {
	a := g.nodes[roleA].r
	return a.Quiesce(g.t.Context(), placement.Quiesce{Attempt: id(70), Epoch: 2, Predecessor: a.hash})
}

// grants counts the grants that A wrote.
func grants(lines []string) (n int) {
	for _, l := range lines {
		if strings.HasPrefix(l, "append record.NormalGrant ") {
			n++
		}
	}
	return n
}

// wantQuiesced is an answer without an open slot: it says the frontier of A's grants, which its
// cut reaches.
func (g *gateLife) wantQuiesced(why string) placement.Quiesced {
	g.t.Helper()
	q, err := g.quiesce()
	if err != nil || q.Head != nil || len(q.Boundary) != 1 {
		g.t.Fatalf("%s: %+v, %v", why, q, err)
	}
	if cut := q.Boundary[0]; q.IssuedThrough != g.granted || cut.Selected.Slot.Serial != g.granted || cut.Volume != g.authority.Volumes[0].Volume || cut.Selected.Slot.Authority != g.nodes[roleA].r.hash {
		g.t.Fatalf("%s: %+v, and A sent a grant of %d", why, q, g.granted)
	}
	return q
}

// The stop comes at every single frame that A writes and every message that it sends in a whole
// life in turn. No grant is written after it but the one that is being written then. All else of
// the life goes on: every slot with a grant is published or resolved, every write ends as done or
// as one without effect, reads and a checkpoint go on, and no session ends for it.
func TestAStopOfNewGrantsAtEveryPoint(t *testing.T) {
	total := 0
	for _, line := range func() []string { g := newGateLife(t, 9700, withRights); g.life(); return g.all() }() {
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
			g := newGateLife(t, 9700+uint64(k), withRights)
			issued := g.closureOfA().issued
			n, before := 0, 0
			g.each = func() {
				g.mu.Lock()
				defer g.mu.Unlock()
				if n++; n == k {
					issued.Stop()
					before = len(g.lines)
				}
			}
			g.life()
			g.each = nil
			g.try(roleC, "last")
			g.try(roleB, "last of B")
			all := g.all()
			fail := func(why string, args ...any) {
				t.Helper()
				t.Fatalf("stop at line %d: %s\n%s", before, fmt.Sprintf(why, args...), strings.Join(all, "\n"))
			}
			if grants(all[before+1:]) != 0 {
				fail("a grant after it")
			}
			var ends []string // of the writes
			for _, line := range all {
				if strings.HasPrefix(line, "-> create ") {
					ends = append(ends, line)
				}
				if code, write := strings.CutPrefix(line, "-> create "); write && code != "OK" && code != fsapi.Unavailable.Error() && code != fsapi.Exists.Error() && code != fsapi.IO.Error() {
					fail("a write ended with %s", code)
				}
			}
			for _, line := range ends[len(ends)-2:] {
				if line != "-> create "+fsapi.Unavailable.Error() {
					fail("a last write: %s", line)
				}
			}
			if g.granted == 0 {
				return // stopped before the first grant: nothing to answer (below)
			}
			q := g.wantQuiesced("the end of the life")
			if again := g.wantQuiesced("asked again"); !reflect.DeepEqual(q, again) || g.published() != g.granted {
				fail("%+v and then %+v; published %d of %d", q, again, g.published(), g.granted)
			}
			if code := g.read(roleC); code != fsapi.OK && code != fsapi.NotFound {
				fail("a read: %s", code)
			}
			if err := g.nodes[roleA].r.SlotWait(); err == nil || !strings.Contains(err.Error(), "WAITING(quiesce)") {
				fail("the status says %v", err)
			}
		})
	}
}

// What A refuses it refuses before the stop: it goes on granting.
func TestARefusedQuiesceStopsNothing(t *testing.T) {
	g := newGateLife(t, 9790, withRights)
	a := g.nodes[roleA].r
	if q, err := g.quiesce(); !errors.Is(err, placement.ErrNotReady) || g.closureOfA().issued.Stopped() {
		t.Fatal("nothing granted yet:", q, err)
	}
	g.try(roleC, "one")
	for _, i := range []int{roleA, roleB, roleC} {
		named := a.hash
		if i == roleA {
			named[0]++ // of an attempt that is over, or that this node does not know
		}
		if q, err := g.nodes[i].r.Quiesce(t.Context(), placement.Quiesce{Predecessor: named}); !errors.Is(err, placement.ErrNotReady) {
			t.Fatal("node", i, q, err)
		}
	}
	g.try(roleB, "two")
	if g.granted != 2 || g.closureOfA().issued.Stopped() || a.SlotWait() != nil {
		t.Fatal("A stopped:", g.granted, a.SlotWait())
	}

	g = newGateLife(t, 9791) // without rights nobody counts the grants
	g.try(roleC, "one")
	if q, err := g.quiesce(); !errors.Is(err, fsapi.Unsupported) {
		t.Fatal(q, err)
	}
	r := newRunWorldWith(t, 9792, func(_ int, c *RoleConfig) { withRunRights(c) })
	r.ready()
	ra := r.nodes[roleA].r
	if err := r.published(r.asks("own"), "own"); err != nil {
		t.Fatal(err)
	}
	if q, err := ra.Quiesce(t.Context(), placement.Quiesce{Predecessor: ra.hash}); !errors.Is(err, fsapi.Unsupported) || r.closure().issued.Stopped() {
		t.Fatal("an A with runs:", q, err)
	}
	if err := r.published(r.asks("next"), "next"); err != nil {
		t.Fatal(err)
	}
}

// C holds a slot when the stop comes. A names it, and what it published before. A write that waits
// behind it hears that it has no effect. C returns and its write is done, and then nothing is open.
func TestQuiesceNamesTheSlotOfAnotherOrigin(t *testing.T) {
	c := newClientWorldLimited(t, 9793, ClientOptions{ReadTimeout: time.Second, HolderWait: time.Hour}, simLimits, withRights)
	c.writes(roleB, "one")
	a := c.nodes[roleA].r
	ask := func() (placement.Quiesced, error) {
		return a.Quiesce(t.Context(), placement.Quiesce{Predecessor: a.hash})
	}
	r, resume := c.pausedWrite(roleC)
	behind, err := c.create(roleB, "behind")
	if err != nil {
		t.Fatal(err)
	}
	q, err := ask()
	if err != nil || q.Head == nil || *q.Head != c.nodes[roleC].launch.Node || len(q.Boundary) != 1 || q.Boundary[0].Selected.Slot.Serial+1 != q.IssuedThrough {
		t.Fatalf("%+v, %v", q, err)
	}
	resume()
	if code := c.code(r); code != fsapi.OK {
		t.Fatal("the write with the grant:", code)
	}
	if code := c.code(behind); code != fsapi.Unavailable {
		t.Fatal("the write behind it:", code)
	}
	last, err := ask()
	if err != nil || last.Head != nil || last.IssuedThrough != q.IssuedThrough || last.Boundary[0].Selected.Slot.Serial != q.IssuedThrough {
		t.Fatalf("%+v, %v", last, err)
	}
}

// N7: a write of A's own is open, in each of its three phases. A gives no answer until the write
// is published, and the write is done. Only an A with runs has writes of its own, which Quiesce
// refuses; so its two halves are called here.
func TestQuiesceWaitsForAnOwnSlot(t *testing.T) {
	for _, phase := range []uint8{1, acceptedChoice, acceptedResult} {
		r := newRunWorldWith(t, 9800+uint64(phase), func(_ int, c *RoleConfig) { withRunRights(c) })
		r.ready()
		w, held := r.heldEnvelope(t, phase)
		cl := r.closure()
		h, _ := cl.machine.Holder()
		cl.issued.Stop()
		for range 2 {
			if q, err := cl.quiesced(t.Context()); !errors.Is(err, placement.ErrNotReady) || q.IssuedThrough != 0 {
				t.Fatalf("phase %d: %+v, %v", phase, q, err)
			}
		}
		// In the queue of the session, as it came: B's next acceptance may not overtake it.
		wire, err := transport.EncodeNormalFrame(held, transport.MaxMessage, runtimeCapability)
		if err == nil {
			err = r.net.carriers[roleA].Deliver(held.Class, wire)
		}
		if err != nil {
			t.Fatal(err)
		}
		r.net.settle()
		if err := r.published(w, "own"); err != nil {
			t.Fatalf("phase %d: %v", phase, err)
		}
		if q, err := cl.quiesced(t.Context()); err != nil || q.Head != nil || q.IssuedThrough != h.Slot.Serial || q.Boundary[0].Selected.Slot != h.Slot {
			t.Fatalf("phase %d: %+v, %v", phase, q, err)
		}
	}
}

// What waits at A without a grant and without an open slot, for room or for a plan, is answered by
// the call itself: no step may follow that would do it.
func TestQuiesceAnswersWhatWaits(t *testing.T) {
	g := newGateLife(t, 9805, withRights)
	g.try(roleC, "one")
	q, p := g.net.b.claim(roleC, "waits")
	q.Document.Internal.Intent = createIntent(p)
	cl := g.closureOfA()
	if err := cl.sequence(t.Context(), func(context.Context) error {
		return cl.machine.Submit(sequencer.Request{Wire: q, Launch: g.nodes[roleC].launch, Command: p.Command, Cred: p.Cred, Allocation: p.Allocation})
	}); err != nil || g.quiescent() {
		t.Fatal(err)
	}
	g.wantQuiesced("a request waits")
	if all := g.all(); !g.quiescent() || !strings.Contains(all[len(all)-1], "RequestReply state 2 code 14") {
		t.Fatal("it waits on:", all[len(all)-1])
	}
}

// Without the right of A, or after a grant whose write failed, there is no answer.
func TestNoAnswerOfAStoppedOrAnUncertainA(t *testing.T) {
	g := newGateLife(t, 9810, withRights)
	g.try(roleC, "one")
	g.net.settle()
	right := rightOf(t, g.nodes[roleA].r, fence.SequencerGate)
	right.Stop()
	if q, err := g.quiesce(); !errors.Is(err, ErrGateStopped) {
		t.Fatal(q, err)
	}
	if err := g.nodes[roleA].r.SlotWait(); !errors.Is(err, ErrGateStopped) {
		t.Fatal("the takeover is not named first:", err)
	}

	g = newGateLife(t, 9811, withRights)
	g.try(roleC, "one")
	g.closureOfA().source.fenced.Store(true) // A's journal takes nothing more
	if _, err := g.create(roleC, "two"); err != nil {
		t.Fatal(err)
	}
	g.until("a grant that failed", func() bool {
		_, err := g.closureOfA().issued.Flush(t.Context())
		return err != nil
	})
	if q, err := g.quiesce(); !errors.Is(err, participant.ErrUncertain) {
		t.Fatal(q, err)
	}
}

// The stop ends with its authority: the successor grants, and what an attempt that is over asks
// late neither lifts the stop of the old one nor reaches the new one.
func TestTheStopEndsWithItsAuthority(t *testing.T) {
	g := newGateLife(t, 9820, withRights)
	g.try(roleC, "one")
	g.wantQuiesced("before the move")
	a := g.nodes[roleA].r
	old, was := a.hash, g.closureOfA().issued
	next := lookNext(g.authority)
	hash, err := record.NormalAuthorityHash(next)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.roles.takeRights(next, hash); err != nil {
		t.Fatal(err)
	}
	right, err := a.roles.rights[hash].of(fence.SequencerGate)
	if err != nil {
		t.Fatal(err)
	}
	if now := grantsOf(right); now == was || now.Stopped() || !was.Stopped() {
		t.Fatal("the successor has the count of the old authority")
	}
	if _, err := a.Quiesce(t.Context(), placement.Quiesce{Predecessor: hash}); !errors.Is(err, placement.ErrNotReady) || grantsOf(right).Stopped() {
		t.Fatal("an authority that is not installed yet:", err)
	}
	if again, err := a.roles.rights[old].of(fence.SequencerGate); err != nil || !grantsOf(again).Stopped() {
		t.Fatal("the stop is lifted", err)
	}
}
