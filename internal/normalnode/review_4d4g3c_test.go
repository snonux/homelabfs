package normalnode

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Review of r15 4d-4g part 3, slice 3c (r15-one-order-4d4g3c, 2e942160), my own attacks:
// the pin of B's copy of A's stream, its two ends and its bound. Report:
// REVIEW-r15-4d4g-3.md, part 2i. A test that shows a finding logs it and says "cured" once
// it no longer occurs.

// lookPins is what node pins of stream, with a copy that ends at frame last.
func lookPins(t *testing.T, r *Replication, stream record.OriginStream, last uint64) (from uint64, why string, held bool) {
	t.Helper()
	pins, err := r.partnerPins(t.Context(), stream, last)
	if err != nil {
		t.Fatal(err)
	}
	if len(pins) == 0 {
		return 0, "", false
	}
	return pins[0].From, pins[0].ID, true
}

// The launches of B and the pin, over real disks. An own write is answered and B lets it
// go, so its fragment and result are on B's disk and A's alone. Then A loses its power,
// alone or with B, and the successor's authority is installed. At each step the test asks
// each node what it pins of the old stream of A:
//
//   - B under the old authority pins from the slot's grant;
//   - a B that came back as another launch has no authority and pins nothing, and it
//     cannot take the old authority again, so no trim of that launch runs under it;
//   - under the successor B and C keep the whole copy of the old stream, B also as
//     another launch;
//   - no disk but that of a node that is A has a checkpoint of the closure, so on B's
//     disk neither end of a pin is ever read.
func TestLook3cTheLaunchesOfBAndThePin(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("B too %v", both), func(t *testing.T) {
			w := newReleasedWorld(t, 240)
			first := w.authority
			write := w.asks("own")
			s := write.status()
			if !effect(s) {
				t.Fatalf("the own write: %+v", s)
			}
			if held, receipts := w.release(); held != 0 || receipts != 1 {
				t.Fatalf("B holds %d slots and has %d receipts", held, receipts)
			}
			oldA := w.nodes[roleA]
			stream := originStream(first, oldA.launch.Node, oldA.r.roles.cfg.Journal)
			const last = 1 << 20 // the copy's end, as the trim would say it; beyond every frame here
			b := w.nodes[roleB].r
			if from, why, held := lookPins(t, b, stream, last); !held || from != s.Grant.Sequence || !strings.Contains(why, "B released") {
				t.Fatalf("B under the authority of the write pins %v from %d (%s), want from the grant %d", held, from, why, s.Grant.Sequence)
			}
			w.cut(both)
			b = w.nodes[roleB].r
			if both {
				if _, why, held := lookPins(t, b, stream, last); held {
					t.Fatalf("a launch without an authority pins: %s", why)
				}
				err := b.Install(first)
				t.Logf("B as another launch, before the successor: it pins nothing, and the install of the old authority there says: %v", err)
				if err == nil {
					if _, _, held := lookPins(t, b, stream, last); !held {
						t.Log("FINDING: another launch of B takes the old authority and pins nothing of A's stream under it")
					}
				}
			} else if from, _, held := lookPins(t, b, stream, last); !held || from != s.Grant.Sequence {
				t.Fatalf("B lives on under the old authority and pins %v from %d", held, from)
			}
			w.lookOn()
			if !w.begin() {
				t.Fatal("the successor does not begin")
			}
			for _, role := range []int{roleB, roleC} {
				r := w.nodes[role].r
				from, why, held := lookPins(t, r, stream, last)
				if !held || from != 0 || !strings.Contains(why, "another authority") {
					t.Fatalf("under the successor node %d pins %v from %d (%s) of the old stream of A, want the whole copy", role, held, from, why)
				}
				ends, err := r.roles.ends(t.Context(), w.authority)
				if err != nil {
					t.Fatal(err)
				}
				if len(ends) != 0 {
					t.Logf("node %d has a checkpoint of the closure on its disk: %+v (P4 would be cured for it)", role, ends)
				}
			}
			if !w.shows("own") {
				t.Fatal("the successor does not show the write")
			}
		})
	}
}

// P4: nothing ends a pin on a B that is not A. The checkpoint of the closure, from which
// both ends are read, is written by the sequencer alone and on its own disk
// (checkpointer.beside; TestClientCheckpointPublishes: "B and C never touch theirs"). So in
// a world with real disks and a real catch-up a B with runs has no end, and with a small
// bound its copy of A's stream stands still at PIN_FULL for as many steps as one likes,
// while A writes on. The other copies are not held up: C takes A's frames, and B takes C's.
func TestLook3cAFullPinEndsWithNothingThatBDoes(t *testing.T) {
	w := newTrimWorld(t, 364)
	b, svc := w.w.nodes[roleB].r, w.svc[roleB]
	s := w.own(roleA).Stream()
	b.roles.cfg.runs = &runsConfig{partnerPin: 1}
	defer func() { b.roles.cfg.runs = nil }()
	svc.step(t.Context())
	if p := b.PartnerPin(); p == nil || !p.Full {
		t.Fatalf("the pin with a bound of one byte: %v", p)
	}
	ends, err := b.roles.ends(t.Context(), w.w.authority)
	if err != nil {
		t.Fatal(err)
	}
	had, hadC := svc.current().receiver.Status(s).Through, w.through(roleC, roleB)
	w.write(roleA, 5)
	w.write(roleC, 5)
	w.until("C has A's frames and B has C's", func() bool {
		svc.step(t.Context())
		return w.through(roleA, roleC) >= had+5 && w.through(roleC, roleB) >= hadC+5
	})
	for range 50 {
		w.tick()
	}
	p := b.PartnerPin()
	now := svc.current().receiver.Status(s).Through
	if now != had {
		t.Fatalf("at a full pin B's copy of A's stream went from frame %d to %d", had, now)
	}
	o, _ := w.svc[roleA].DeliveryObservation()
	if p == nil || !p.Full {
		t.Logf("P4 is cured in this world: the pin ended by itself (%v)", p)
		return
	}
	t.Logf("P4: B's disk says of the ends: %d cuts. After 5 frames of A and 50 steps the pin is %s; B's copy of A stands at frame %d, C's at %d; A's delivery has converged: %v", len(ends), p, now, w.through(roleA, roleC), o.Converged)
}

// What a full pin does to a writer of A's own. The pin is full from the first write on,
// so B releases nothing, and its ordinary role keeps every slot. The test asks for own
// writes one behind the other, with B's release after each, and says how many are answered
// before the role is full and what the first one behind them is told. No answered write
// may be missing from the view, and with room in the pin again the release goes on.
func TestLook3cAWriterAtAFullPin(t *testing.T) {
	r := newRunWorldWith(t, 241, func(role int, c *RoleConfig) {
		c.planner = resumingPlanner
		if role == roleB {
			c.holds = func(context.Context, []record.NormalRef) error { return nil }
		}
	})
	r.readyChecked()
	b := r.nodes[roleB].r
	b.pinned.Store(&PartnerPin{Authority: b.hash, Stream: r.streamOfA(), Why: pinUnknown, Bytes: 2, Limit: 1, Full: true})
	const most = 40
	answered := 0
	var stuck *ownAsk
	stuckName := ""
	for i := range most {
		name := fmt.Sprintf("own%d", i)
		w := r.asks(name)
		s := w.status()
		if mine, err := b.releaseOwn(); !mine || !errors.Is(err, fsapi.NoSpace) || !strings.Contains(err.Error(), "PIN_FULL") {
			t.Fatalf("B's release at a full pin: %v, %v", mine, err)
		}
		if !effect(s) {
			stuck, stuckName = &w, name
			if r.shows(name) && s.State == origin.Replied {
				t.Fatalf("%s is shown and its client was told %+v", name, s)
			}
			break
		}
		if !r.shows(name) {
			t.Fatalf("%s was answered and is not shown", name)
		}
		answered++
	}
	held := len(r.partner().Writes().Retained())
	if stuck == nil {
		t.Logf("%d own writes are answered at a full pin; B's ordinary role holds %d slots in RAM and released none", answered, held)
	} else {
		t.Logf("at a full pin %d own writes are answered and B's role holds %d slots; the next is told %+v (%v); A says: %v; the carriers say: %v, %v", answered, held, stuck.status(), stuck.err,
			r.nodes[roleA].r.RestartWait(), r.net.carriers[roleA].LastError(), r.net.carriers[roleB].LastError())
	}
	b.pinned.Store(nil)
	if mine, err := b.releaseOwn(); !mine || err != nil {
		t.Fatalf("B's release with room: %v, %v", mine, err)
	}
	if left := len(r.partner().Writes().Retained()); left >= held && held > 0 {
		t.Fatalf("with room B's role still holds %d of %d slots", left, held)
	}
	if stuck != nil {
		r.reopen() // a new session, as a carrier makes one behind a refusal
		if s := stuck.status(); !effect(s) || !r.shows(stuckName) {
			t.Logf("FINDING: with room in the pin and on a new session the write that waited is still %+v, shown %v", s, r.shows(stuckName))
			return
		}
		t.Log("with room in the pin and on a new session the write that waited is answered")
	}
	if w := r.asks("behind"); !effect(w.status()) || !r.shows("behind") {
		t.Fatalf("a write behind the full pin: %+v", w.status())
	}
}
