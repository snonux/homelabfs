package receiver

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// RED until task sc5 is built (docs/spec/Checkpoints-W3-lease-holder.md, "sc5").
//
// A replica that writes nothing itself has one budget of checkpoints per
// instance, and only its own writes begin the next instance. So it stops
// confirming for good, although nearly its whole stream is free.
//
// The failure to survive: no trim makes room for as long as a node is away, the
// others write on, and the replica loses power again and again. It must go on
// confirming, claim nothing after a crash that it does not hold, and still keep
// three quarters of its stream for its own writes.
func TestQuietReplicaKeepsConfirming(t *testing.T) {
	const frames, instances = 16, 8 // 2 checkpoints per instance, 16 per stream
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: frames, Bytes: 64 << 10}, Instances: instances})
	f := newForeign(t, origins[0])
	confirm := func() Status {
		l.ingest(f.next())
		l.flush()
		return l.rcv.Status(f.stream)
	}
	for n := uint64(1); n <= frames; n++ {
		if st := confirm(); st.CheckpointThrough != n || st.Blocked {
			t.Fatalf("frame %d is durable but not confirmed, with %d of %d places free: %+v", n, frames*instances-len(l.ownFrames()), frames*instances, st)
		}
		if n%5 == 0 { // the budget is counted from the stream, not from memory
			l.sim.Crash()
			l.open()
		}
	}
	for range frames * instances { // nobody trims: the limit must hold
		confirm()
	}
	if st := l.rcv.Status(f.stream); !st.Blocked || st.State != StateOK {
		t.Fatalf("no limit reached, or not shown: %+v", st)
	}
	checkpoints := 0
	for _, r := range l.ownFrames() {
		if _, ok := r.Payload.(record.NormalFrontier); ok {
			checkpoints++
		}
	}
	if limit := frames * instances / 4; checkpoints > limit {
		t.Fatalf("%d checkpoints in a stream of %d places, want at most %d", checkpoints, frames*instances, limit)
	}
	fillOwn(t, l, frames*instances) // every other place takes an own write
}
