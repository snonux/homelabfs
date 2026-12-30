package etcdgate

// Attacks of the review of the cures (task ad5; docs/reviews/REVIEW-ad5-t13.md, "The cures"). A test with Shows in its name
// passes while the finding is there.

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// counted counts the looks.
type counted struct {
	*world
	looks int
}

func (c *counted) GateLook(ctx context.Context, volume, node fsapi.UUID) (coord.GateLook, error) {
	c.looks++
	return c.world.GateLook(ctx, volume, node)
}

// etcd-accept at a node whose gate is open is refused before it looks. A look that fails, or that finds an attempt, is a
// detection (P7, T2), and only a round closes the gate for it: no round waits for one that belongs to a command.
func TestReviewR3AcceptAtAnOpenGateDoesNotLook(t *testing.T) {
	w := newWorld(t).opened()
	c := &counted{world: w}
	w.k.cfg.Reader = c
	e := w.k.Status().Etcd
	w.etcd.SetQuorum(false)
	w.accept(e, NotWaiting)
	w.etcd.SetQuorum(true)
	w.reserve(40)
	w.accept(e, NotWaiting)
	if w.is(Open); c.looks != 0 {
		t.Fatalf("%d looks", c.looks)
	}
	w.round()
	w.is(Superseded)
}

// The same command before any round has seen the old copy is refused. The round then closes the gate and writes it down, and
// the copy is accepted as any other.
func TestReviewR3AcceptAtAnOpenGateSkipsNoRecord(t *testing.T) {
	w := newWorld(t).opened()
	old := w.etcd.SaveRevision()
	w.reserveNothing()
	w.round()
	if err := w.etcd.RestoreRevision(old); err != nil {
		t.Fatal(err)
	}
	w.accept(Etcd{77, 1}, NotWaiting)
	w.round()
	w.is(Closed)
	w.accept(Etcd{77, 1}, "")
	w.round()
	w.is(Open)
	if got := w.kinds(); len(got) != 3 || got[2] != fence.Withdrawn {
		t.Fatalf("%v", got)
	}
}

// The gate opened while the others were asked: then nothing is to be accepted any more, and what this node saw stays.
func TestReviewR3AcceptBehindAnOpening(t *testing.T) {
	w := restored(t, (*world).reserveNothing)
	named, seen := w.k.Status().Etcd, w.k.seen
	var opened history
	r := new(Refused)
	if err := w.k.Accept(t.Context(), named, func(context.Context, coord.GateLook) error {
		w.accept(named, "")
		w.round()
		w.is(Open)
		opened = w.k.seen
		return nil
	}); !errors.As(err, &r) || r.Name != NotWaiting {
		t.Fatal(err)
	}
	if w.is(Open); w.k.seen != opened || opened == seen {
		t.Fatalf("%+v, %+v", w.k.seen, opened)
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
		c.round() // so that c knows the look behind which the gate is open, also if etcd-accept comes first and makes none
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
				if before == Superseded {
					break
				}
				err := w.k.Accept(t.Context(), c.k.Status().Etcd, func(context.Context, coord.GateLook) error {
					if c.rng.IntN(3) == 0 {
						c.fault()
					}
					return nil
				})
				if r := new(Refused); err == nil {
					if before == Open {
						t.Fatalf("seed %d: accepted at an open gate", seed)
					}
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
