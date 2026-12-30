package exclusion_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// The power goes at each write around the question, the request, the proof and the floor. What left the node is on its
// disk, the guest is stopped once, no nonce is used again, and the attempt or the next one gets its proof.
func TestAPowerCutAtEachWrite(t *testing.T) {
	for _, next := range []bool{false, true} {
		var b *bench
		var c takeover.Case
		prepare := func(t *testing.T, d *vfstest.Cut) {
			b = benchOn(t, d)
			c = b.attempt(9)
		}
		run := func(*testing.T, *vfstest.Cut) (err error) {
			for range 3 {
				if _, err = b.step(c); err == nil || takeover.WaitReason(err) == "" && err != nil {
					return err
				}
			}
			return err
		}
		vfstest.Sweep(t, prepare, run, func(t *testing.T, _ *vfstest.Cut) {
			b.t, b.rig.T = t, t
			b.open()
			b.storedAll(c)
			if next {
				b.end(9)
				c = b.attempt(10)
			}
			b.finish(c)
			b.storedAll(c)
			if b.rig.Stops(id(nodeA)) != 1 {
				t.Fatal("stops:", b.rig.Stops(id(nodeA)))
			}
			nonces := map[record.Hash]bool{}
			for _, q := range b.rig.Asked {
				if nonces[q.Nonce] {
					t.Fatal("a nonce twice")
				}
				nonces[q.Nonce] = true
			}
		})
	}
}

// storedAll: every question and every request of the attempt that came to the broker is in the log.
func (b *bench) storedAll(c takeover.Case) {
	b.t.Helper()
	all, err := b.asks.Exchanges(c.Attempt)
	if err != nil {
		b.t.Fatal(err)
	}
	stored := map[record.Hash]bool{}
	for _, x := range all {
		if stored[x.Nonce] = true; !x.Question {
			stored[digest(x.Sent)] = true
		}
	}
	for _, q := range b.rig.Asked {
		if q.Attempt == c.Attempt && !stored[q.Nonce] {
			b.t.Fatal("a question left that is not on the disk")
		}
	}
	for _, raw := range b.rig.Sent {
		if decoded(b.t, raw).Recovery == c.Attempt && !stored[digest(raw)] {
			b.t.Fatal("a request left that is not on the disk")
		}
	}
}
