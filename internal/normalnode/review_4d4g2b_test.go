package normalnode

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of r15 slice 4d-4g part 2 at 7753c27b, what changed since 842abaf2: the step that
// forgets under B's right and lock, and A's side inside c.sequence. Report:
// REVIEW-r15-4d4g.md, part 2b.

// lookReleaseWorld is a run world with rights whose B has the release; inside runs once, in the
// first question to B's disk.
func lookReleaseWorld(t *testing.T, seed uint64, inside *func()) *runWorld {
	var ran atomic.Bool // not a sync.Once: inside may ask the disk again
	r := newRunWorldWith(t, seed, func(role int, c *RoleConfig) {
		withRunRights(c)
		if role == roleB {
			c.holds = func(context.Context, []record.NormalRef) error {
				if *inside != nil && !ran.Swap(true) {
					(*inside)()
				}
				return nil
			}
		}
	})
	r.ready()
	return r
}

// D4 at B before a release, inside its question to the disk and behind it, and behind a stop
// that follows: it says each time that B's RAM is lost, and names the same frames. A release
// changes nothing of what D4 says; and behind the stop a second release changes nothing of
// what B holds, and B answers no repeat of the fragment.
func TestLook4d4g2bD4AroundARelease(t *testing.T) {
	var inside func()
	r := lookReleaseWorld(t, 180, &inside)
	b := r.nodes[roleB].r
	sent := r.data()
	w := r.asks("own")
	if err := r.published(w, "own"); err != nil {
		t.Fatal(err)
	}
	toB, _ := sent()
	fragment, grant := fragmentOf(t, toB), *w.status().Grant
	ledger := partnerLedger{streamLedger{b.roles.cfg.Journals.(*SharedJournals), r.authority, b.local.Node, b.roles.cfg.Journal}, &b.roles.partners}
	d4 := func(when string) string {
		refs, ram, err := ledger.Preserve(t.Context())
		if err != nil || ram != participant.RAMLost {
			t.Fatalf("D4 %s: RAM %v, %v", when, ram, err)
		}
		return fmt.Sprint(refs)
	}
	before := d4("before the release")
	var within string
	inside = func() { within = d4("inside the question to the disk") }
	if _, err := b.releaseOwn(); err != nil {
		t.Fatal(err)
	}
	p := r.partner()
	if _, held := p.Writes().Holding(grant); held || len(p.receipts.choices) != 1 {
		t.Fatalf("the release: the role holds the slot %v, %d receipts", held, len(p.receipts.choices))
	}
	if after := d4("behind the release"); within != before || after != before {
		t.Fatalf("D4 names other frames around a release: %s, %s, %s", before, within, after)
	}
	stopAll(t, b, fence.PartnerMemory)
	if d4("behind the stop") != before {
		t.Fatal("D4 names other frames behind the stop")
	}
	if _, err := b.releaseOwn(); err != nil {
		t.Fatal(err)
	}
	if len(p.receipts.choices) != 1 || len(p.receipts.answers) != 3 {
		t.Fatalf("behind the stop a release changed the receipts: %d, %d", len(p.receipts.choices), len(p.receipts.answers))
	}
	again := r.data()
	if err := b.Data(t.Context(), r.net.b.header(roleA, roleB), fragment); err != nil {
		t.Fatalf("a repeat at a stopped B: %v", err)
	}
	r.net.settle()
	if _, got := again(); len(got) != 0 {
		t.Fatalf("a stopped B answered a repeat of a slot that it let go: %d frames", len(got))
	}
	sealed, err := b.roles.partners.Seal(b.hash)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[record.NormalRef]int{}
	for _, raw := range sealed {
		ref, err := record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		seen[ref]++
		if seen[ref] > 1 {
			t.Fatalf("the seal gives a frame of kind %d twice", ref.Kind)
		}
	}
}

// FINDING F1. Two releases at once. Both read the role and the disk for the same slot. The
// first forgets it and keeps the receipt. The second notes the receipt again, hears from the
// role that the slot went meanwhile, and takes "its" receipt back: the one of the first.
// Then the slot is neither in the role nor in the receipts: a seal does not give its choice,
// and a repeat is not answered as before. Only the catch-up calls the release, one step at
// a time, so it needs a second caller; but the rule "in the role or in the receipts" then
// fails to the unsafe side. The test showed what B did; turned round with the cure of F1, it
// fails if the slot is in neither (part 9 of the transactions, item 3).
func TestLook4d4g2bTwoReleasesAtOnce(t *testing.T) {
	var inside func()
	r := lookReleaseWorld(t, 181, &inside)
	b := r.nodes[roleB].r
	w := r.asks("own")
	if err := r.published(w, "own"); err != nil {
		t.Fatal(err)
	}
	grant := *w.status().Grant
	var nested error
	inside = func() { _, nested = b.releaseOwn() } // a whole release inside the question of another
	if _, err := b.releaseOwn(); err != nil || nested != nil {
		t.Fatalf("two releases: %v, %v", err, nested)
	}
	p := r.partner()
	_, held := p.Writes().Holding(grant)
	_, receipt := p.receipts.choices[grant]
	switch {
	case held && !receipt, !held && receipt:
		t.Log("the slot is in the role or in the receipts: F1 is cured")
	case held && receipt:
		t.Fatal("the slot is in the role and in the receipts")
	default:
		sealed, err := b.roles.partners.Seal(b.hash)
		if err != nil {
			t.Fatal(err)
		}
		choices := 0
		for _, raw := range sealed {
			if ref, err := record.NormalReference(raw); err == nil && ref.Kind == record.NormalChoiceKind && ref.Creator == r.nodes[roleA].launch {
				choices++
			}
		}
		t.Fatalf("F1: the slot is neither in the role nor in the receipts (%d answers kept); the seal gives %d choices of A", len(p.receipts.answers), choices)
	}
}

// A stopped A and B's acceptance of an own write, which had no test. A's right as the
// sequencer is stopped while B's COMMIT_ACCEPT is on its way. When it comes, A keeps
// nothing of it as evidence and steps nothing: the Machine has no choice, the write is not
// shown, and the origin has no reply. The same for B's PREPARED_ACCEPT, which only keeps.
func TestLook4d4g2bAStoppedAKeepsNothingOfBsAcceptance(t *testing.T) {
	for _, phase := range []uint8{1, acceptedChoice, acceptedResult} {
		t.Run(fmt.Sprintf("phase %d", phase), func(t *testing.T) {
			r := newRunWorldWith(t, 182, func(_ int, c *RoleConfig) { withRunRights(c) })
			r.ready()
			var mu sync.Mutex
			var held []byte
			bl := r.nodes[roleB].launch
			r.net.lose.set(func(f transport.Frame) bool {
				if !r.lookBetweenAB(f) {
					return false
				}
				rec, err := record.DecodeNormal(f.Body)
				if err != nil || rec.Creator != bl {
					return false
				}
				a, ok := rec.Payload.(record.MemoryAcceptance)
				if !ok || uint8(a.Phase) != phase {
					return false
				}
				mu.Lock()
				defer mu.Unlock()
				held = f.Body
				return true
			})
			w := r.asks("own")
			r.net.lose.set(nil)
			mu.Lock()
			frame := held
			mu.Unlock()
			if frame == nil {
				t.Fatalf("B sent no acceptance of phase %d; the origin is %+v", phase, w.status())
			}
			ref, err := record.NormalReference(frame)
			if err != nil {
				t.Fatal(err)
			}
			a, cl := r.nodes[roleA].r, r.closure()
			before := w.status().State
			own := w.origin.Own(*w.status().Grant)
			if len(own) == 0 {
				t.Fatal("the origin has no frames of the slot")
			}
			kept := func() (n int) {
				if _, ok := cl.frames.Frame(ref); ok {
					n++
				}
				for _, raw := range own {
					if x, err := record.NormalReference(raw); err == nil {
						if _, ok := cl.frames.Frame(x); ok {
							n++
						}
					}
				}
				return n
			}
			had := kept()
			stopAll(t, a, fence.SequencerGate)
			err = a.Data(t.Context(), r.net.b.header(roleB, roleA), frame)
			r.net.settle()
			t.Logf("a stopped A and B's acceptance of phase %d: %v; the origin was %v and is %v", phase, err, before, w.status().State)
			if now := kept(); now != had {
				t.Fatalf("a stopped A kept %d frames of evidence more", now-had)
			}
			if r.shows("own") || w.status().State == origin.Replied {
				t.Fatalf("a stopped A published: shown %v, the origin is %v", r.shows("own"), w.status().State)
			}
		})
	}
}
