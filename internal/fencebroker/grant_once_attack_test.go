package fencebroker

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The identities of a grant that was interrupted and then replaced leave no trace, so they can be granted once more. That
// costs no proof: neither about that launch, nor, if it is stopped first, about the one between.
func TestAReplacedInterruptedGrantCostsNoProof(t *testing.T) {
	t.Parallel()
	m, m2 := grantedLaunch(1), grantedLaunch(2)
	for _, between := range []bool{false, true} { // whether m2 is stopped before m is granted again
		r := newRig(t)
		r.exec.exitAfter = 0
		mustComplete(t, r, on(t, oldLaunch(0), 1))
		r.store.CrashAfter(1)
		if err := r.authorize(m); !errors.Is(err, ErrCrashed) {
			t.Fatal(err)
		}
		r.restart()
		if err := errors.Join(r.authorize(m2), r.b.CheckLaunch(uid(0x10), m2)); err != nil {
			t.Fatal(err)
		}
		if between {
			r.exec.vms = map[record.UUID]*vmState{}
			if err := r.firstCheck(mustComplete(t, r, on(t, m2, 2)), m2); err != nil {
				t.Errorf("the one between: %v", err)
			}
		}
		if err := errors.Join(r.authorize(m), r.b.CheckLaunch(uid(0x10), m)); err != nil {
			t.Fatal(err)
		}
		r.exec.vms = map[record.UUID]*vmState{}
		if err := r.firstCheck(mustComplete(t, r, on(t, m, 3)), m); err != nil {
			t.Errorf("between %v: %v", between, err)
		}
	}
}

// Nothing is refused for good: after any refused grant, killed at any write, a launch with two new identities is
// granted, may start, and its proof is good.
func TestNewIdentitiesAreAlwaysGranted(t *testing.T) {
	t.Parallel()
	for kill := range 3 {
		r := newRig(t)
		r.exec.exitAfter = 0
		mustComplete(t, r, on(t, oldLaunch(0), 1))
		for n := range byte(4) {
			if kill > 0 {
				r.store.CrashAfter(kill)
			}
			_ = r.authorize(grantedLaunch(n))
			r.restart()
			for _, l := range repeats(grantedLaunch(n)) {
				if err := r.authorize(l); !errors.Is(err, ErrConflict) {
					t.Errorf("kill %d, %d: %v", kill, n, err)
				}
			}
		}
		last := grantedLaunch(9)
		if err := errors.Join(r.authorize(last), r.b.CheckLaunch(uid(0x10), last)); err != nil {
			t.Fatal(err)
		}
		r.exec.vms = map[record.UUID]*vmState{}
		if err := r.firstCheck(mustComplete(t, r, on(t, last, 2)), last); err != nil {
			t.Error(err)
		}
	}
}
