package normalnode

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of r15 slice 4d-4g part 2 (6e767606), my own attacks. Report: REVIEW-r15-4d4g.md,
// part 2.

// said is what B sent A of its ordinary role: each acceptance, also one that was lost.
type said struct {
	mu       sync.Mutex
	accepted []record.MemoryAcceptance
}

// cutAfter lets n DATA frames between A and B through and loses all behind them. It notes
// each acceptance that B sent, lost or not: B holds it as given.
func (r *runWorld) cutAfter(n int) (*said, func() int) {
	s := &said{}
	passed, lost := 0, 0
	b := r.nodes[roleB].launch
	r.net.lose.set(func(f transport.Frame) bool {
		if !r.lookBetweenAB(f) {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if rec, err := record.DecodeNormal(f.Body); err == nil && rec.Creator == b {
			if a, ok := rec.Payload.(record.MemoryAcceptance); ok {
				s.accepted = append(s.accepted, a)
			}
		}
		if passed < n {
			passed++
			return false
		}
		lost++
		return true
	})
	return s, func() int { s.mu.Lock(); defer s.mu.Unlock(); return lost }
}

// within fails if what the seal gave lacks a frame that B accepted as chosen or as result,
// or the fragment of such a slot. It returns how many acceptances it looked at.
func (s *said) within(t *testing.T, cut int, sealed [][]byte) int {
	t.Helper()
	have := map[record.NormalRef]bool{}
	grants := map[record.NormalRef]bool{}
	for _, raw := range sealed {
		ref, err := record.NormalReference(raw)
		if err != nil {
			t.Fatalf("cut %d: the seal gives a frame that does not read: %v", cut, err)
		}
		have[ref] = true
		if rec, err := record.DecodeNormal(raw); err == nil {
			if f, ok := rec.Payload.(record.OriginFragment); ok {
				if g, err := record.NormalReference(f.GrantBytes); err == nil {
					grants[g] = true
				}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, a := range s.accepted {
		if a.Phase != acceptedChoice && a.Phase != acceptedResult {
			continue
		}
		n++
		if !have[a.Target] {
			t.Fatalf("cut %d: B accepted a frame in phase %d, and the seal does not give it", cut, a.Phase)
		}
		if !grants[a.Grant] {
			t.Fatalf("cut %d: B accepted the choice of a slot, and the seal does not give its fragment", cut)
		}
	}
	return n
}

// reopen ends the session between A and B at both ends and opens the next.
func (r *runWorld) reopen() {
	id := r.net.b.sessions[[2]int{roleA, roleB}]
	r.nodes[roleA].r.CloseSession(id)
	r.nodes[roleB].r.CloseSession(id)
	r.net.settle()
	r.net.open(roleA, roleB)
	r.net.settle()
}

// A seal behind each number of frames of an own write, alone and behind a stop of B's right
// as the memory. The seal gives each frame that B accepted as chosen or as result, with its
// fragment: never less than B acknowledged. Behind the seal B says nothing more, on the next
// session neither, and a write that had no reply before gets none; nothing stands still.
func TestLook4d4g2ASealAtEachStepGivesWhatBAccepted(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(fmt.Sprintf("behind a stop %v", stop), func(t *testing.T) {
			t.Parallel()
			looked, replied := 0, 0
			for cut := 0; ; cut++ {
				r := newRunWorldWith(t, 170, func(_ int, c *RoleConfig) {
					c.planner = resumingPlanner
					if stop {
						withRunRights(c)
					}
				})
				r.readyChecked()
				b := r.nodes[roleB].r
				words, lost := r.cutAfter(cut)
				w := r.asks("own")
				wasLost, before := lost(), w.status().State
				if stop {
					stopAll(t, b, fence.PartnerMemory)
				}
				sealed, err := b.roles.partners.Seal(b.hash)
				if err != nil {
					t.Fatalf("cut %d: %v", cut, err)
				}
				looked += words.within(t, cut, sealed)
				words.mu.Lock()
				given := len(words.accepted)
				words.mu.Unlock()
				r.net.lose.set(func(f transport.Frame) bool { // nothing is lost any more, and B is heard
					if rec, err := record.DecodeNormal(f.Body); r.lookBetweenAB(f) && err == nil && rec.Creator == r.nodes[roleB].launch {
						if a, ok := rec.Payload.(record.MemoryAcceptance); ok {
							words.mu.Lock()
							words.accepted = append(words.accepted, a)
							words.mu.Unlock()
						}
					}
					return false
				})
				r.reopen()
				r.reopen()
				words.mu.Lock()
				behind := len(words.accepted) - given
				words.mu.Unlock()
				if behind != 0 {
					t.Fatalf("cut %d: behind the seal B gave %d acceptances", cut, behind)
				}
				after := w.status().State
				if before == origin.Replied {
					replied++
				} else if after == origin.Replied {
					t.Fatalf("cut %d: the write had no reply at the seal (%v) and has one behind it", cut, before)
				}
				again, err := b.roles.partners.Seal(b.hash)
				if err != nil || len(again) != len(sealed) {
					t.Fatalf("cut %d: a second seal gives %d frames and the first gave %d: %v", cut, len(again), len(sealed), err)
				}
				if wasLost == 0 {
					if replied == 0 || looked == 0 {
						t.Fatalf("%d cuts: %d replied, %d acceptances looked at: the cuts do not go through an own write", cut, replied, looked)
					}
					t.Logf("%d cuts, %d acceptances of a choice or a result looked at, %d writes had their reply", cut, looked, replied)
					return
				}
			}
		})
	}
}

// Two installs of the same authority on B behind each number of frames of an own write. B
// keeps its roles. On the next session the write ends once: with its reply and shown, or
// cancelled before a grant and not shown; and the next write goes the whole way.
func TestLook4d4g2TwoInstallsOnBAtEachStepOfAnOwnWrite(t *testing.T) {
	t.Parallel()
	for cut := 0; ; cut++ {
		r := newRunWorldWith(t, 171, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
		r.readyChecked()
		_, lost := r.cutAfter(cut)
		w := r.asks("own")
		wasLost := lost()
		r.net.lose.set(nil)
		role := r.partner()
		for range 2 {
			if err := r.nodes[roleB].r.Install(r.authority); err != nil {
				t.Fatalf("cut %d: %v", cut, err)
			}
			r.net.settle()
		}
		if r.partner() != role {
			t.Fatalf("cut %d: B's roles were made again", cut)
		}
		r.reopen()
		s := w.status()
		switch {
		case w.err != nil:
			t.Fatalf("cut %d: %v", cut, w.err)
		case s.State == origin.Replied && r.shows("own"):
		case s.Grant == nil && !r.shows("own"):
		default:
			t.Fatalf("cut %d (%d lost): the origin is %+v, shown %v; carriers %v, %v", cut, wasLost, s, r.shows("own"), r.net.carriers[roleA].LastError(), r.net.carriers[roleB].LastError())
		}
		if err := r.published(r.asks("next"), "next"); err != nil {
			t.Fatalf("cut %d: the next write: %v", cut, err)
		}
		if wasLost == 0 {
			t.Logf("%d cuts", cut)
			return
		}
	}
}

// FINDING A1. A second install of the same authority on A in the middle of an own write. A
// keeps its closure and its Machine, where the slot of the write is open; the install
// releases A's origin and builds a new one, which knows nothing of the slot. Nobody chooses
// for it any more. The test shows, behind each number of frames, what becomes of the write,
// of the next own write and of a write of C.
func TestLook4d4g2ASecondInstallOnAInTheMiddleOfAnOwnWrite(t *testing.T) {
	t.Parallel()
	stood, went := 0, 0
	for cut := 0; ; cut++ {
		r := newRunWorldWith(t, 175, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
		r.readyChecked()
		_, lost := r.cutAfter(cut)
		w := r.asks("own")
		wasLost := lost()
		r.net.lose.set(nil)
		a := r.nodes[roleA].r
		if err := a.Install(r.authority); err != nil {
			t.Fatalf("cut %d: %v", cut, err)
		}
		r.net.settle()
		a.selfChecked(a.hash)
		for _, role := range []int{roleB, roleC} {
			if err := a.peerChecked(r.net.open(roleA, role), earlierRuleClients|earlierRulePhaseSlots); err != nil {
				t.Fatalf("cut %d: %v", cut, err)
			}
		}
		r.net.settle()
		s := w.status()
		if s.State == origin.Replied != r.shows("own") && s.State == origin.Replied {
			t.Fatalf("cut %d: the origin has its reply and the view does not show the write", cut)
		}
		next := r.asks("next")
		r.create("of C")
		own, other := next.status().State == origin.Replied && r.shows("next"), r.shows("of C")
		if own != other {
			t.Fatalf("cut %d: the next own write went %v and a write of C %v", cut, own, other)
		}
		if own {
			went++
		} else {
			stood++
			if s.State == origin.Replied || s.Grant == nil {
				t.Fatalf("cut %d: A stands still, and the write before is %+v", cut, s)
			}
			t.Logf("A1, cut %d: the write is %v with a grant, its origin says %q, A shows it %v; the next own write is %v and a write of C is not shown; A's wait: %v", cut, s.State, fmt.Sprint(w.origin.Blocked()), r.shows("own"), next.status().State, a.RestartWait())
		}
		if wasLost == 0 {
			t.Logf("%d cuts: behind %d of them A stands still, behind %d it goes on", cut+1, stood, went)
			return
		}
	}
}

// FINDING Q1. The release reads B's disk outside B's lock, between the receipt and the
// role's forgetting. A seal in that time gives the slot's three frames from the role and its
// choice once more from the receipt, and the role then lets the slot go behind the seal,
// although the rule says that a sealed B releases nothing. Nothing is missing in the seal;
// it has one frame twice, and what B holds afterwards is less than what the seal named as
// held. The test shows what B does today.
func TestLook4d4g2ASealInTheMiddleOfARelease(t *testing.T) {
	var b *Replication
	var once sync.Once
	var sealed [][]byte
	var sealErr error
	r := newRunWorldWith(t, 172, func(role int, c *RoleConfig) {
		if role == roleB {
			c.holds = func(context.Context, []record.NormalRef) error {
				once.Do(func() { sealed, sealErr = b.roles.partners.Seal(b.hash) })
				return nil
			}
		}
	})
	r.ready()
	w := r.asks("own")
	if err := r.published(w, "own"); err != nil {
		t.Fatal(err)
	}
	grant := *w.status().Grant
	b = r.nodes[roleB].r
	if _, err := b.releaseOwn(); err != nil {
		t.Fatal(err)
	}
	if sealErr != nil || len(sealed) == 0 {
		t.Fatalf("the seal inside the release: %d frames, %v", len(sealed), sealErr)
	}
	seen, twice := map[record.NormalRef]int{}, 0
	for _, raw := range sealed {
		ref, err := record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		if seen[ref]++; seen[ref] == 2 {
			twice++
		}
	}
	kinds := map[uint16]int{}
	for ref := range seen {
		if ref.Stream == grant.Stream || ref.Creator == r.nodes[roleA].launch {
			kinds[ref.Kind]++
		}
	}
	if kinds[record.NormalFragmentKind] == 0 || kinds[record.NormalChoiceKind] == 0 || kinds[record.NormalResultKind] == 0 {
		t.Fatalf("the seal lacks a frame of the write: kinds %v", kinds)
	}
	_, held := r.partner().Writes().Holding(grant)
	if twice == 0 && held {
		t.Log("the seal has no frame twice and the role keeps the slot: Q1 is cured")
		return
	}
	t.Logf("Q1: the seal gives %d frames, %d of them twice; behind it the role holds the slot: %v", len(sealed), twice, held)
}

// FINDING H1. A handed-over control message carries the session that it was queued under. If
// that session ended and the next one is bound to A's origin before the worker takes the
// message, the message is refused, rightly, but the session that is ended for it is the
// one of A's origin NOW: the new one, which did nothing. A carried message ends its own.
// It costs one session, not more: what the short session queued is taken while the origin
// is still bound to it. The test shows what A does today.
func TestLook4d4g2AHandedOverMessageOfAnEndedSession(t *testing.T) {
	r := newRunWorldWith(t, 173, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
	r.readyChecked()
	if err := r.published(r.asks("own"), "own"); err != nil {
		t.Fatal(err)
	}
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
	stale := record.NormalControl{Header: old, Payload: record.Published{}}
	if err := r.net.carriers[roleA].handOver(ownMessage{control: &stale}); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	a.mu.Lock()
	s, open := a.sessions[now.Session]
	ready := open && s.ready
	a.mu.Unlock()
	if ready {
		t.Log("the new session lives: H1 is cured")
	} else {
		t.Logf("H1: a message of the ended session ended the new one: %v", r.net.carriers[roleA].LastError())
	}
	r.net.open(roleA, roleB)
	r.net.settle()
	if err := r.published(r.asks("next"), "next"); err != nil {
		t.Fatalf("the next write: %v", err)
	}
}

// The result of an own write reaches B before its certificate, and its DURABLE before both.
// B gives no RESULT_ACCEPT without the certificate, so A publishes nothing and its origin
// has no reply. With certificate, result and DURABLE in their order the write is published,
// once; and all three again change nothing.
func TestLook4d4g2AResultBeforeItsCertificate(t *testing.T) {
	r := newRunWorld(t, 174)
	r.ready()
	var mu sync.Mutex
	var certificate, result []byte
	var durable *record.NormalControl
	a, bn := r.nodes[roleA].launch, r.nodes[roleB].launch.Node
	r.net.lose.set(func(f transport.Frame) bool {
		if f.Source != a.Node || f.Destination != bn {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		if f.Kind == transport.Data {
			ref, err := record.NormalReference(f.Body)
			switch {
			case err != nil || ref.Creator != a:
			case ref.Kind == record.NormalSelectionKind:
				certificate = f.Body
				return true
			case ref.Kind == record.NormalResultKind:
				result = f.Body
				return true
			}
			return false
		}
		if c, err := record.DecodeControl(f.Body); err == nil {
			if d, ok := c.Payload.(record.Durable); ok && d.Last.Kind == record.NormalResultKind {
				durable = &c
				return true
			}
		}
		return false
	})
	w := r.asks("own")
	r.net.lose.set(nil)
	mu.Lock()
	defer mu.Unlock()
	if certificate == nil || result == nil || durable == nil {
		t.Fatalf("A sent B certificate %v, result %v, DURABLE %v", certificate != nil, result != nil, durable != nil)
	}
	if s := w.status(); s.State == origin.Replied || r.shows("own") {
		t.Fatalf("without B's RESULT_ACCEPT the origin is %+v, shown %v", s, r.shows("own"))
	}
	b, header := r.nodes[roleB].r, r.net.b.header(roleA, roleB)
	if err := b.Control(t.Context(), *durable); err != nil {
		t.Fatalf("the DURABLE first: %v", err)
	}
	if err := b.Data(t.Context(), header, result); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("the result before its certificate: %v", err)
	}
	r.net.settle()
	if s := w.status(); s.State == origin.Replied || r.shows("own") {
		t.Fatalf("B has no certificate, and the origin is %+v, shown %v", s, r.shows("own"))
	}
	for round := range 2 {
		if err := b.Data(t.Context(), header, certificate); err != nil {
			t.Fatalf("round %d, the certificate: %v", round, err)
		}
		if err := b.Data(t.Context(), header, result); err != nil {
			t.Fatalf("round %d, the result: %v", round, err)
		}
		if err := b.Control(t.Context(), *durable); err != nil {
			t.Fatalf("round %d, the DURABLE: %v", round, err)
		}
		r.net.settle()
		if round == 0 {
			if err := r.published(w, "own"); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Logf("after all of it again: the origin is %v; carriers %v, %v", w.status().State, r.net.carriers[roleA].LastError(), r.net.carriers[roleB].LastError())
	if s := w.status(); s.State != origin.Replied || !r.shows("own") {
		t.Fatalf("after a repeat the origin is %+v", s)
	}
}
