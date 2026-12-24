package receiver

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Second look at hb5, F2: the flush asks before each write.

// The permission comes and goes at any write of any pass, as when a promise is refused, or
// its floor cannot be read for a moment; now and then the power goes too. No frame is
// written without a yes just before it, a pass that is refused says so, no checkpoint is
// taken for written that is not, and once the permission stays, all are confirmed.
func TestLookPermissionComesAndGoes(t *testing.T) {
	refused, written := 0, 0
	for seed := range uint64(6) {
		r := rand.New(rand.NewPCG(seed, 41))
		l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 60 + r.IntN(30), Bytes: 1 << 20}, Instances: 64})
		l.loan = seed%2 == 0
		steady, yes := false, 0
		// open puts the question into the receiver that the lab opened.
		open := func() {
			l.openTrimmed()
			l.rcv.cfg.Permitted = func() bool {
				if steady || r.IntN(9) > 0 {
					yes++
					return true
				}
				return false
			}
		}
		open()
		given := make([]*foreign, turnWork+r.IntN(2*turnWork))
		for i := range given {
			given[i] = newForeign(t, origins[i%3])
			given[i].stream.Journal = record.UUID{0: 1, 15: byte(i + 1)}
			l.ingest(given[i].next())
		}
		for pass := range 25 {
			before := l.own.Next()
			yes = 0
			err := l.rcv.Flush(context.Background())
			wrote := int(l.own.Next() - before)
			written += wrote
			if errors.Is(err, ErrNotPermitted) {
				refused++
			} else if err != nil {
				t.Fatal(err)
			}
			if wrote > yes {
				t.Fatalf("seed %d, pass %d: %d frames after %d permissions", seed, pass, wrote, yes)
			}
			at := l.confirmed(fmt.Sprintf("seed %d, pass %d", seed, pass), given)
			for _, f := range given {
				st := l.rcv.Status(f.stream)
				if st.State != StateOK {
					t.Fatalf("seed %d: %+v", seed, st)
				}
				if _, ok := at[f.stream]; !ok && !st.Pending {
					t.Fatalf("seed %d, pass %d: a stream without a checkpoint is not pending", seed, pass)
				}
			}
			if r.IntN(6) == 0 {
				l.sim.Crash()
				open()
			}
			for range r.IntN(60) { // begins new instances, which have room for checkpoints
				l.ownWrite()
			}
			for range r.IntN(10) {
				l.ingest(given[r.IntN(len(given))].next())
			}
		}
		steady = true
		for range 25 {
			for range 40 {
				l.ownWrite()
			}
			l.flush()
		}
		l.confirmed("in the end", given)
		last := map[record.OriginStream]uint64{}
		for _, f := range l.ownFrames() {
			if c, ok := f.Payload.(record.NormalFrontier); ok {
				last[c.Stream] = c.Durable
			}
		}
		for i, f := range given {
			if last[f.stream] != uint64(len(f.frames)) {
				t.Fatalf("seed %d: stream %d is confirmed up to %d of %d", seed, i, last[f.stream], len(f.frames))
			}
		}
	}
	t.Logf("%d passes refused, %d frames", refused, written)
	if refused < 60 || written < 500 {
		t.Fatal("this shows little")
	}
}
