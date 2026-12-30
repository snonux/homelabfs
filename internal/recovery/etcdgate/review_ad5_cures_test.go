package etcdgate

// Attacks of the second look at the cures (task ad5; docs/reviews/REVIEW-ad5-t10.md, "The cures"): C4 of the review of T13.

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
)

// The copy comes while the gate is open. Then every order of four calls, a round, the command, and the command of a person who
// goes away while the others are asked, with the disk refusing each write in turn, once or from then on. The gate and the status say the
// same after each call, an open gate is never accepted at, no opening lacks its records, and all ends open once the disk is well.
func TestReviewCuresAcceptInEveryOrderWithEachWriteRefused(t *testing.T) {
	const calls, most = 4, 9
	taken := 0
	for order := range 3 * 3 * 3 * 3 {
		for fail := range most {
			for _, stays := range []bool{false, true} {
				w := newWorld(t).opened()
				c := &chaos{world: w, rng: rand.New(rand.NewPCG(1, 1))}
				w.k.cfg.Reader = c
				old := w.etcd.SaveRevision()
				w.reserveNothing()
				c.round()
				if err := w.etcd.RestoreRevision(old); err != nil {
					t.Fatal(err)
				}
				w.disk.fail, w.disk.crash = fail, stays
				seed := uint64(order*1000 + fail)
				for i, o := 0, order; i < calls; i, o = i+1, o/3 {
					before := c.k.Status().State
					if o%3 == 0 {
						c.round()
						c.check(seed, before)
						continue
					}
					ctx, end := context.WithCancel(t.Context())
					err := w.k.Accept(ctx, Etcd{77, 1}, func(context.Context, coord.GateLook) error {
						if o%3 == 2 {
							end()
						}
						return nil
					})
					end()
					if err == nil && before == Open {
						t.Fatalf("order %d, write %d: accepted at an open gate", order, fail)
					}
					if err == nil {
						taken++
					}
					if r := new(Refused); before == Open && (!errors.As(err, &r) || r.Name != NotWaiting) {
						t.Fatalf("order %d, write %d: %v", order, fail, err)
					}
					if c.k.Status().State != before {
						c.check(seed, before)
					}
				}
				w.disk.fail = 0
				c.round()
				if c.k.Status().State != Open {
					_ = w.k.Accept(t.Context(), Etcd{77, 1}, nobody)
				}
				for range 3 {
					before := c.k.Status().State
					c.round()
					c.check(seed, before)
				}
				if s := c.k.Status(); s.State != Open {
					t.Fatalf("order %d, write %d, stays %t: %+v", order, fail, stays, s)
				}
			}
		}
	}
	if taken < 300 {
		t.Fatalf("%d were accepted: the test tests nothing", taken)
	}
}
