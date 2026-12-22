package receiver

import (
	"context"
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
)

// trimLease grants a release of the lab's own stream through cover.
type trimLease struct{ cover uint64 }

func (l trimLease) Acquire(context.Context, record.UUID) (retention.Lease, error) { return l, nil }
func (l trimLease) Release() error                                                { return nil }
func (l trimLease) Grant() retention.Grant {
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	return retention.Grant{Lease: id(90), Authority: sha256.Sum256([]byte("a")), Checkpoint: sha256.Sum256([]byte("d")),
		Streams: []retention.StreamGrant{{Stream: ownStream(), Checkpoint: l.cover, Floors: floors}}}
}

// trimOwn releases r's own stream through cover and reopens the shared source
// in place, as the retention GC does.
func trimOwn(t *testing.T, l *lab, cover uint64) {
	t.Helper()
	ctx := context.Background()
	mkdirs(t, l.sim, "intents")
	res, err := retention.Trim(ctx, retention.TrimConfig{Self: l.self, Own: l.own, OwnStream: ownStream(), Target: l.own, TargetStream: ownStream(),
		Backend: l.sim, Intents: l.sim, IntentDir: "intents", Leases: trimLease{cover},
		Discharge: retention.DischargeFunc(func(context.Context, record.NormalRef) ([]record.Launch, error) { return nil, nil })})
	if err != nil || res.Through != cover {
		t.Fatalf("trim: %+v %v", res, err)
	}
	if err := l.own.Reopen(ctx); err != nil {
		t.Fatal(err)
	}
}

// A trim of r's own stream may pass the receiver's scan position: the frames
// between are other writers'. The receiver goes on from the new base, keeps
// the checkpoints it knows and writes the next one at the right sequence
// (task ib5, W3 "Not done" 9).
func TestFlushAfterOwnStreamTrimmedPastCursor(t *testing.T) {
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 64 << 10}, Instances: 16})
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.flush() // own 1..2: OriginOpen and a checkpoint
	fillOwn(t, l, 8)
	trimOwn(t, l, 6) // the receiver has scanned through 2; 9 is the release frame
	if st := l.rcv.Status(f.stream); st.CheckpointThrough != 1 || st.Pending {
		t.Fatalf("known checkpoint dropped: %+v", st)
	}
	l.ingest(f.next())
	l.flush()
	if st := l.rcv.Status(f.stream); st.CheckpointThrough != 2 || st.Pending || st.State != StateOK {
		t.Fatalf("after the trim: %+v", st)
	}
	if ins := l.own.Instances(); ins[0].First != 7 || ins[len(ins)-1].Last != 10 {
		t.Fatalf("own stream %+v", ins)
	}
	l.sim.Crash()
	l.open()
	if st := l.rcv.Status(f.stream); st.CheckpointThrough != 2 || st.Through != 2 {
		t.Fatalf("reopened: %+v", st)
	}
}
