package etcdgate

// Attacks of the review of the cures (task ad5; docs/reviews/REVIEW-ad5-t13.md, "The cures"). A test with Shows in its name
// passes while the finding is there.

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
)

// etcd-accept at a node whose gate is open looks first and asks afterwards whether anything is to be accepted. A look that
// fails, or that finds an attempt, is a detection (P7, T2), but here it only refuses the command: the gate stays open until
// the next round, which waited for this look.
func TestReviewR3ShowsALookOfAcceptClosesNoGate(t *testing.T) {
	w := newWorld(t).opened()
	e := w.k.Status().Etcd
	w.etcd.SetQuorum(false)
	w.accept(e, NoAnswer)
	w.is(Open)
	w.etcd.SetQuorum(true)
	w.reserve(40)
	w.accept(e, NotWaiting)
	w.is(Open)
	w.round()
	w.is(Superseded)
}

// The same command before any round has seen the old copy: it is taken, though the gate does not wait for it. The gate never
// closes, and no record of the uncertainty is written here or in etcd.
func TestReviewR3ShowsAcceptAtAnOpenGateSkipsTheRecords(t *testing.T) {
	w := newWorld(t).opened()
	old := w.etcd.SaveRevision()
	w.reserveNothing()
	w.round()
	if err := w.etcd.RestoreRevision(old); err != nil {
		t.Fatal(err)
	}
	w.accept(Etcd{77, 1}, "")
	w.is(Open)
	w.round()
	w.is(Open)
	if n := len(w.log.Records()); n != 0 {
		t.Fatalf("cured? %d records", n)
	}
}

// Old copies, other faults and etcd-accept in any order, by a person who names whatever the status shows. The gate is open
// only behind a good look without an attempt and with its withdrawal on both sides, it never opens over an attempt that this
// node saw and the copy forgot, and it opens again once a copy that has the authority was accepted.
func TestReviewR3AcceptInAnyOrder(t *testing.T) {
	accepted, refused := 0, 0
	for seed := range uint64(400) {
		w := newWorld(t).opened()
		c := &chaos{world: w, rng: rand.New(rand.NewPCG(seed, 31))}
		w.k.cfg.Reader = c
		copies, life := []coord.MemoryRevision{w.etcd.SaveRevision()}, w.node.life
		sawAttempt := false
		for n := range 60 {
			before := c.k.Status().State
			switch c.rng.IntN(6) {
			case 0:
				copies = append(copies, w.etcd.SaveRevision())
			case 1:
				if err := w.etcd.RestoreRevision(copies[c.rng.IntN(len(copies))]); err != nil {
					t.Fatal(err)
				}
			case 2:
				if before == Open || before == Superseded { // the open gate is the two findings above
					break
				}
				err := w.k.Accept(t.Context(), c.k.Status().Etcd, func(context.Context, coord.GateLook) error {
					if c.rng.IntN(3) == 0 {
						c.fault()
					}
					return nil
				})
				if r := new(Refused); err == nil {
					accepted++
				} else if errors.As(err, &r) {
					refused++
				}
				if c.node.life == life {
					c.check(seed, before)
				}
			case 3:
				c.fault()
			case 4:
				if n > 40 && seed%2 == 0 && !sawAttempt {
					c.etcd.SetQuorum(true)
					if look, err := w.controller.GateLook(t.Context(), id(5), id(4)); err == nil && look.Reservation == nil {
						w.reserve(40)
					}
				}
			}
			before = c.k.Status().State
			c.round()
			if c.node.life == life {
				c.check(seed, before)
			} else { // another launch, which the authority does not name: the real node holds nothing then
				life, sawAttempt = c.node.life, false
			}
			if s := c.k.Status().State; s == Superseded {
				sawAttempt = true
			} else if sawAttempt && s == Open {
				t.Fatalf("seed %d: open behind an attempt that this launch saw", seed)
			}
		}
	}
	if accepted < 100 || refused < 20 {
		t.Fatalf("%d accepted, %d refused: the test tests nothing", accepted, refused)
	}
	t.Logf("%d accepted, %d refused", accepted, refused)
}
