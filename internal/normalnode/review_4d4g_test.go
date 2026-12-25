package normalnode

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 slice 4d-4g part 1 (43c39e77), my own attacks. Report: REVIEW-r15-4d4g.md.

// heldBack is what A sent B and the test kept from it.
type heldBack struct {
	mu       sync.Mutex
	fragment []byte
	choice   []byte
	durables []record.NormalControl
}

// holdBack keeps A's choice from B if choice is set, and A's DURABLE for it if durable is
// set, and notes them and the fragment.
func (r *runWorld) holdBack(choice, durable bool) *heldBack {
	h := &heldBack{}
	a, b := r.nodes[roleA].launch.Node, r.nodes[roleB].launch.Node
	r.net.lose.set(func(f transport.Frame) bool {
		if f.Source != a || f.Destination != b {
			return false
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if f.Kind == transport.Data {
			ref, err := record.NormalReference(f.Body)
			switch {
			case err != nil:
			case ref.Kind == record.NormalFragmentKind:
				h.fragment = bytes.Clone(f.Body)
			case ref.Kind == record.NormalChoiceKind:
				h.choice = bytes.Clone(f.Body)
				return choice
			}
			return false
		}
		c, err := record.DecodeControl(f.Body)
		if err != nil {
			return false
		}
		if d, ok := c.Payload.(record.Durable); ok && d.Last.Kind == record.NormalChoiceKind {
			h.durables = append(h.durables, c)
			return durable
		}
		return false
	})
	return h
}

// get is what was held back; it fails if the choice or its DURABLE is not there.
func (h *heldBack) get(t *testing.T) (fragment, choice []byte, durable record.NormalControl) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.fragment == nil || h.choice == nil || len(h.durables) == 0 {
		t.Fatalf("A sent B fragment %v, choice %v and %d DURABLEs", h.fragment != nil, h.choice != nil, len(h.durables))
	}
	return h.fragment, h.choice, h.durables[0]
}

// The spec names it as not shown: a DURABLE that overtakes its frame. B keeps it, answers
// nothing, and answers when the frame comes.
func TestLook4d4gADurableThatComesBeforeItsFrame(t *testing.T) {
	r := newRunWorld(t, 130)
	r.ready()
	held := r.holdBack(true, true)
	w, ok := r.own("own")
	if !ok || w.err != nil {
		t.Fatal(ok, w.err)
	}
	_, choice, durable := held.get(t)
	b := r.nodes[roleB].r
	if h, _ := r.heldAtB(w); len(h.Accepted) != 1 || w.state() != origin.Committed {
		t.Fatalf("before the choice B gave %d acceptances, and the origin is %v", len(h.Accepted), w.state())
	}
	if err := b.Control(t.Context(), durable); err != nil {
		t.Fatalf("a DURABLE before its frame: %v", err)
	}
	r.net.settle()
	if h, _ := r.heldAtB(w); len(h.Accepted) != 1 {
		t.Fatalf("B answered a DURABLE whose frame it does not have: %d acceptances", len(h.Accepted))
	}
	if err := b.Data(t.Context(), r.net.b.header(roleA, roleB), choice); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	if err := r.accepted(w); err != nil {
		t.Fatal(err)
	}
	// The same DURABLE again, and the choice again: answered as before, nothing new is held.
	if err := b.Control(t.Context(), durable); err != nil {
		t.Fatalf("the DURABLE again: %v", err)
	}
	if err := b.Data(t.Context(), r.net.b.header(roleA, roleB), choice); err != nil {
		t.Fatalf("the choice again: %v", err)
	}
	if h, _ := r.heldAtB(w); len(h.Accepted) != 2 {
		t.Fatalf("B holds %d acceptances", len(h.Accepted))
	}
	r.carriersWell()
}

// FINDING R1. The DURABLEs that wait for their frame are never forgotten: not with the next
// fragment, which forgets the frames, not with a session, not with an install. Eight that
// name frames which never come fill the place for the life of B's process, and from then on
// B refuses each DURABLE that overtakes its frame, INVALID, and the session ends. A well A
// does not send such DURABLEs, so this needs an A that is wrong; but then B does not get
// well again. The test shows what B does today.
func TestLook4d4gEightDurablesThatWaitForEver(t *testing.T) {
	r := newRunWorld(t, 131)
	r.ready()
	held := r.holdBack(true, true)
	w, ok := r.own("own")
	if !ok || w.err != nil {
		t.Fatal(ok, w.err)
	}
	_, choice, durable := held.get(t)
	b := r.nodes[roleB].r
	d := durable.Payload.(record.Durable)
	for i := range ownWaiting {
		stale := d
		stale.Through += uint64(100 + i)
		stale.Last.Sequence = stale.Through
		c := durable
		c.Payload = stale
		if err := b.Control(t.Context(), c); err != nil {
			t.Fatalf("stale DURABLE %d: %v", i, err)
		}
	}
	if err := b.Install(r.authority); err != nil { // the role is kept, and what waits in it
		t.Fatal(err)
	}
	r.net.settle()
	r.net.open(roleA, roleB)
	r.net.settle()
	durable.Header = r.net.b.header(roleA, roleB)
	err := b.Control(t.Context(), durable)
	if !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("the true DURABLE before its frame, behind eight that wait for ever: %v", err)
	}
	t.Logf("R1: B refuses a DURABLE that overtakes its frame for the life of the process: %v", err)
	// In the other order B is well: the frame first.
	if err := b.Data(t.Context(), durable.Header, choice); err != nil {
		t.Fatal(err)
	}
	if err := b.Control(t.Context(), durable); err != nil {
		t.Fatal(err)
	}
	if h, _ := r.heldAtB(w); len(h.Accepted) != 2 {
		t.Fatalf("B holds %d acceptances", len(h.Accepted))
	}
}

// FINDING R2. A fragment forgets the choice that B keeps, also a fragment that B has
// already, which is answered as before. If it comes between A's choice and the DURABLE for
// it, the DURABLE finds no frame, waits, and B answers nothing and refuses nothing: A's
// write stands until the session ends for another reason. The test shows what B does today,
// and that the choice sent again ends it.
func TestLook4d4gAFragmentAgainBetweenTheChoiceAndItsDurable(t *testing.T) {
	r := newRunWorld(t, 132)
	r.ready()
	held := r.holdBack(false, true)
	w, ok := r.own("own")
	if !ok || w.err != nil {
		t.Fatal(ok, w.err)
	}
	fragment, choice, durable := held.get(t)
	b, header := r.nodes[roleB].r, r.net.b.header(roleA, roleB)
	if err := b.Data(t.Context(), header, fragment); err != nil {
		t.Fatalf("the fragment again: %v", err)
	}
	if err := b.Control(t.Context(), durable); err != nil {
		t.Fatalf("the DURABLE: %v", err)
	}
	r.net.settle()
	h, _ := r.heldAtB(w)
	if len(h.Accepted) == 2 {
		t.Log("B answered the choice: R2 is cured")
		return
	}
	if err := r.net.carriers[roleB].LastError(); err != nil {
		t.Fatalf("B's carrier says %v", err)
	}
	t.Logf("R2: B holds %d acceptance for a choice whose DURABLE it has: it answers nothing and refuses nothing", len(h.Accepted))
	if err := b.Data(t.Context(), header, choice); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	if err := r.accepted(w); err != nil {
		t.Fatalf("with the choice again: %v", err)
	}
}

// S1 of the review, turned round with its cure. Item 4 says that a B whose phase role was
// sealed refuses each new slot of the ordinary role. It did not: the seal ended the phase
// role and told A, but the order was not lost, so the ordinary role took a new slot behind
// the seal. Now Seal loses the order too (origintxn.Partner.Seal). A gave the grant and sent
// the fragment before B was sealed; B gets it afterwards and refuses it, the session ends,
// and A's origin stays where its fragment is durable. The author's
// TestALostBRefusesAsOwnWrite returns before it comes here, because A hears first.
func TestLook4d4gASealedBBehindAGrant(t *testing.T) {
	r := newRunWorld(t, 133)
	r.ready()
	id := r.net.b.sessions[[2]int{roleA, roleB}]
	toB := r.net.links[id][0]
	toB.mu.Lock()
	toB.live = false
	toB.mu.Unlock()
	w, ok := r.own("own")
	if !ok || w.err != nil {
		t.Fatal(ok, w.err)
	}
	b := r.nodes[roleB].r
	first, err := b.roles.partners.Seal(b.hash)
	if err != nil {
		t.Fatal(err)
	}
	if !r.partner().Known().Lost {
		t.Fatal("a sealed B does not say that it is lost")
	}
	err = toB.start()
	r.net.settle()
	if h, held := r.heldAtB(w); held {
		t.Fatalf("a B that was sealed, and says that it is lost, took a new slot of the ordinary role and gave %d acceptances", len(h.Accepted))
	}
	if refusal := r.net.carriers[roleB].LastError(); !errors.Is(refusal, memory.ErrLost) {
		t.Fatalf("B's refusal of the new slot: %v (the link: %v)", refusal, err)
	}
	if w.state() != origin.Staged {
		t.Fatalf("behind B's refusal A's origin is %v", w.state())
	}
	again, err := b.roles.partners.Seal(b.hash)
	if err != nil || len(again) != len(first) {
		t.Fatalf("a second seal gives %d frames and the first gave %d: %v", len(again), len(first), err)
	}
}

// A slot that is open at B when B is sealed "ends as usual". B prepared the write, then it
// is sealed for a recovery, then A's choice and DURABLE come. What B does is logged: the
// seal gives nothing of the ordinary role, so an acceptance behind it is one that no
// recovery will ask for (item 5: nothing of an own write counts yet).
func TestLook4d4gAChoiceBehindTheSeal(t *testing.T) {
	r := newRunWorld(t, 134)
	r.ready()
	held := r.holdBack(true, true)
	w, ok := r.own("own")
	if !ok || w.err != nil {
		t.Fatal(ok, w.err)
	}
	_, choice, durable := held.get(t)
	b := r.nodes[roleB].r
	sealed, err := b.roles.partners.Seal(b.hash)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range sealed {
		if ref, err := record.NormalReference(raw); err == nil && ref == w.grant {
			t.Fatal("the seal gives the grant of an ordinary write")
		}
	}
	errData := b.Data(t.Context(), r.net.b.header(roleA, roleB), choice)
	errDurable := b.Control(t.Context(), durable)
	r.net.settle()
	h, _ := r.heldAtB(w)
	t.Logf("behind the seal: choice %v, DURABLE %v, B holds %d acceptances, the origin is %v", errData, errDurable, len(h.Accepted), w.state())
	if (len(h.Accepted) == 2) != (errData == nil && errDurable == nil) {
		t.Fatal("B says one thing and holds another")
	}
}

// A frame of A's own on a session that ended is not taken, and B holds what it held.
func TestLook4d4gAFrameOfASessionThatEnded(t *testing.T) {
	r := newRunWorld(t, 135)
	r.ready()
	held := r.holdBack(true, true)
	w, ok := r.own("own")
	if !ok || w.err != nil {
		t.Fatal(ok, w.err)
	}
	_, choice, durable := held.get(t)
	b, old := r.nodes[roleB].r, r.net.b.header(roleA, roleB)
	b.CloseSession(old.Session)
	r.net.settle()
	if err := b.Data(t.Context(), old, choice); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a choice on a session that ended: %v", err)
	}
	if err := b.Control(t.Context(), durable); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a DURABLE on a session that ended: %v", err)
	}
	if h, _ := r.heldAtB(w); len(h.Accepted) != 1 {
		t.Fatalf("B holds %d acceptances", len(h.Accepted))
	}
}

// Item 5 on disks that keep what was not synced, and on disks that tear it: the author's
// cuts are on a disk that loses it. At each sync of A the successor begins without the own
// write, or is refused by name; it never shows the write.
func TestLook4d4gAPowerCutOnDisksThatKeepOrTear(t *testing.T) {
	for _, mode := range []vfs.LossMode{vfs.Keep, vfs.Tear, vfs.Random} {
		for _, both := range []bool{false, true} {
			t.Run(fmt.Sprintf("mode %d, B too %v", mode, both), func(t *testing.T) {
				t.Parallel()
				began, refused := 0, 0
				for at := 1; ; at++ {
					w := newPowerWorld(t, 136, mode)
					if !w.begin() || !w.work(1) {
						t.Fatal("dark")
					}
					p := w.power[roleA]
					p.mu.Lock()
					p.at = p.syncs + at
					p.mu.Unlock()
					write, granted := w.own("own")
					cut := w.dark()
					if !cut {
						if err := w.accepted(write); !granted || err != nil {
							t.Fatalf("cut %d: with the power on B did not take the write: %v", at, err)
						}
					}
					w.net.lose.set(nil)
					w.cut(both)
					w.lineage = append(w.lineage, w.authority)
					err := w.nodes[roleA].r.Install(w.authority)
					w.lineage = w.lineage[:len(w.lineage)-1]
					if err != nil { // by whatever name: a torn disk has more of them
						if !errors.Is(err, ErrEarlierData) {
							t.Fatalf("cut %d: the successor: %v", at, err)
						}
						refused++
					} else {
						began++
						w.finish()
						if w.shows("own") {
							t.Fatalf("cut %d: the successor shows the own write, which nobody selected", at)
						}
					}
					if !cut {
						t.Logf("%d cuts: %d successors began, %d were refused", at-1, began, refused)
						return
					}
				}
			})
		}
	}
}

// An assertion that went with the old TestCertificatesGoBeforeAnOwnGrantToB: the session
// with B ends before A's DURABLE for the fragment. B no longer ends it by refusing the
// fragment, but a session still ends for other reasons. A's origin says that there is no
// session, its slot stays as it is on the disk, and the next session gets all of it again;
// now B takes it then.
//
// B answers the fragment before the session ends. If that answer reached A before the
// session was closed there too, A's origin wrote its choice, and the slot was not Staged any
// more (red under load in 783 of 4000 runs). The order is held, not a time: what B sends A
// on this session waits until both ends have closed it, and is then of a session that ended.
func TestLook4d4gTheSessionEndsBeforeAsDurable(t *testing.T) {
	r := newRunWorldWith(t, 137, func(_ int, c *RoleConfig) {
		c.planner = func(p *fsservice.LogicalPlanner) sequencer.Planner { return p } // an origin that resumes
	})
	ra := r.nodes[roleA].r
	ra.selfChecked(ra.hash)
	for _, role := range []int{roleB, roleC} {
		if err := ra.peerChecked(r.net.open(roleA, role)); err != nil {
			t.Fatal(err)
		}
	}
	id := r.net.b.sessions[[2]int{roleA, roleB}]
	b := r.nodes[roleB].r
	fromB := r.net.links[id][1]
	fromB.mu.Lock()
	fromB.live = false // B's answers wait
	fromB.mu.Unlock()
	var once sync.Once
	r.net.refuse.set(func(f transport.Frame) error {
		c, err := record.DecodeControl(f.Body)
		if _, ok := c.Payload.(record.Durable); err != nil || !ok || f.Destination != r.nodes[roleB].launch.Node {
			return nil
		}
		once.Do(func() { b.CloseSession(id) })
		return nil
	})
	w, ok := r.own("own")
	r.net.refuse.set(nil)
	if !ok || !errors.Is(w.err, ErrNotReady) {
		t.Fatalf("granted %v; the origin behind a session that ended before its DURABLE: %v", ok, w.err)
	}
	if w.state() != origin.Staged {
		t.Fatalf("the slot is %v", w.state())
	}
	if h, _ := r.heldAtB(w); len(h.Accepted) > 1 {
		t.Fatalf("B gave %d acceptances without A's DURABLE", len(h.Accepted))
	}
	r.nodes[roleA].r.CloseSession(id) // as the end of the connection does
	r.net.settle()
	if err := fromB.start(); err != nil { // B's answers come to a session that ended
		t.Logf("what B sent on the ended session: %v", err)
	}
	r.net.settle()
	if w.state() != origin.Staged {
		t.Fatalf("with B's answer on the ended session the slot is %v", w.state())
	}
	r.net.open(roleA, roleB)
	r.net.settle()
	w.err = nil
	if err := r.accepted(w); err != nil {
		t.Fatalf("after the next session: %v", err)
	}
}
