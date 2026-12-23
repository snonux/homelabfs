package count

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// fullCounter is a counter at its identity limit, the charges spread evenly
// over the last spread buckets up to 110, in serial order as normalnode
// charges them.
func fullCounter(tb testing.TB, spread int) *Counter {
	tb.Helper()
	c := newCounter(tb, launchB, 100, Config{})
	for i := range IdentityCredit {
		if o := chargeOne(tb, c, domainB, uint64(i+1), 111-uint64(spread)+uint64(i*spread/IdentityCredit), volA); o != Counted {
			tb.Fatal(o)
		}
	}
	return c
}

// BenchmarkAtTheIdentityLimit measures what the caller's lock is held for at
// 262,144 identities: one summary, the first call of the minute that expires
// them all, and one charge.
func BenchmarkAtTheIdentityLimit(b *testing.B) {
	for _, spread := range []int{1, 5} {
		b.Run(fmt.Sprintf("summary/%d-buckets", spread), func(b *testing.B) {
			c := fullCounter(b, spread)
			for b.Loop() {
				if _, s := summarize(b, c, launchB, 110); s.Requests() != IdentityCredit {
					b.Fatal("not at the limit")
				}
			}
		})
	}
	b.Run("expiry", func(b *testing.B) {
		for range b.N {
			b.StopTimer()
			c := fullCounter(b, 1)
			b.StartTimer()
			c.Advance(110 + DedupHorizon + 1)
			if c.Tracked() != 0 {
				b.Fatal("not expired")
			}
		}
	})
	b.Run("charge", func(b *testing.B) {
		c := fullCounter(b, 5)
		vols := []record.UUID{volA}
		for b.Loop() {
			if o, err := c.Charge(Admission{Identity: Identity{domainB, 1}, Closure: closureX, Volumes: vols, Bucket: 110}); o != Duplicate || err != nil {
				b.Fatal(o, err)
			}
		}
	})
}
