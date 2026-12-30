package exclusion_test

// The question of I5 (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "I5 and V1").

import (
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func (b *bench) again(c takeover.Case) ([]transition.Evidence, error) {
	b.rig.Clock.Advance(2 * time.Hour)
	return b.exc.Again(b.t.Context(), c)
}

// confirmed: I5 gets its evidence, and that stands, also for a later process.
func (b *bench) confirmed(c takeover.Case) []transition.Evidence {
	b.t.Helper()
	ev, err := b.again(c)
	if err != nil || len(ev) != 1 {
		b.t.Fatal(ev, err)
	}
	if ok, err := b.exc.Verify(b.t.Context(), c.Attempt, record.UUID{}, ev); err != nil || !ok {
		b.t.Fatal(ok, err)
	}
	return ev
}

// One question with a nonce of its own, whatever C3 had, and one stored answer for each repeat. Nothing is stopped by it.
func TestI5AsksTheBrokerOnce(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	if _, err := b.again(c); takeover.WaitReason(err) != waitA {
		t.Fatal("I5 without C3:", err)
	}
	b.counts(0, 0, 0)
	first := b.finish(c)
	b.counts(1, 1, 1)
	ev := b.confirmed(c)
	b.counts(2, 1, 1)
	if b.rig.Asked[0].Nonce == b.rig.Asked[1].Nonce || slices.Equal(ev[0].Locator, first[0].Locator) {
		t.Fatal("an old nonce")
	}
	b.open()
	if next := b.confirmed(c); next[0].Digest != ev[0].Digest {
		t.Fatal("another answer")
	}
	b.finish(c) // what C3 has stays what it was
	b.counts(2, 1, 1)
	ev[0].Digest[0]++
	if ok, err := b.exc.Verify(t.Context(), c.Attempt, record.UUID{}, ev); ok || err != nil {
		t.Fatal("any evidence is taken", err)
	}
}

// A broker whose store was put back to before the stop, one that is away, and a node that does not say its floor: I5 waits. No stop is
// ordered, although the guest of A runs again. Once they are back it goes on.
func TestI5WaitsForTheBroker(t *testing.T) {
	b := newBench(t)
	if _, err := b.rig.Run(t.Context(), id(8), codec.Target{}); err != nil {
		t.Fatal(err)
	}
	old := b.rig.Keep()
	c := b.attempt(9)
	b.finish(c)
	now := b.rig.Keep()
	waits := func(what, reason string) {
		t.Helper()
		for range 3 {
			if ev, err := b.again(c); takeover.WaitReason(err) != reason || len(ev) != 0 {
				t.Fatal(what, ev, err)
			}
		}
	}
	b.rig.PutBack(old)
	b.rig.Guest(id(nodeA)).Running = true
	waits("the stop is forgotten", waitA)
	b.rig.PutBack(now)
	b.rig.After = func(string, []byte, error) ([]byte, error) { return nil, errAway }
	waits("no answer", waitA)
	b.rig.After = nil
	b.away[id(nodeC)] = true
	waits("no floor of C", "floor-unknown:"+id(nodeC).String())
	b.away[id(nodeC)] = false
	if len(b.rig.Sent) != 1 || b.rig.Stops(id(nodeA)) != 1 {
		t.Fatal("something was ordered")
	}
	b.confirmed(c)
}

// The power goes at each write of I5. What left the node is on its disk, no nonce is used again, and the same attempt gets its answer.
func TestAPowerCutAtEachWriteOfI5(t *testing.T) {
	var b *bench
	var c takeover.Case
	prepare := func(t *testing.T, d *vfstest.Cut) {
		b = benchOn(t, d)
		c = b.attempt(9)
		b.finish(c)
	}
	run := func(*testing.T, *vfstest.Cut) error { _, err := b.again(c); return err }
	vfstest.Sweep(t, prepare, run, func(t *testing.T, _ *vfstest.Cut) {
		b.t, b.rig.T = t, t
		b.open()
		b.storedAll(c)
		b.confirmed(c)
		b.storedAll(c)
		nonces := map[record.Hash]bool{}
		for _, q := range b.rig.Asked {
			if nonces[q.Nonce] {
				t.Fatal("a nonce twice")
			}
			nonces[q.Nonce] = true
		}
		b.counts(len(b.rig.Asked), 1, 1)
	})
}
