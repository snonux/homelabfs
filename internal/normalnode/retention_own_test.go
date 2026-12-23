package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
)

// ownCheckpointOf is a receiver checkpoint of node id(2) for origin's stream.
func ownCheckpointOf(origin, incarnation record.UUID, through uint64) record.NormalRecord {
	s, self := deliveryStream(origin), record.Launch{Node: id(2), Incarnation: incarnation}
	f := record.NormalFrontier{Stream: s, Received: through, Durable: through}
	if through > 0 {
		last := record.NormalRef{Stream: s, Sequence: through, Creator: record.Launch{Node: origin, Incarnation: id(30)}, Kind: record.NormalOpen, SHA256: record.Hash{byte(through)}}
		f.Sources = []record.SourceCoverage{{Stream: s, Holder: self, Through: through, Last: last}}
	}
	return record.NormalRecord{Creator: self, Payload: f}
}

// refusedCheckpoint encodes and is higher than ownCheckpointOf(id(3), _, 4),
// but does not name the frame it is durable through, so no receiver takes it.
func refusedCheckpoint() record.NormalRecord {
	r := ownCheckpointOf(id(3), id(99), 6)
	f := r.Payload.(record.NormalFrontier)
	f.Sources = nil
	r.Payload = f
	return r
}

func ownPolicy(replica record.UUID) record.NormalRecord {
	return record.NormalRecord{Creator: record.Launch{Node: id(2), Incarnation: id(99)}, Payload: record.ReplicaPolicy{Authority: record.Hash{1}, Volume: id(13), Replica: replica,
		Serial: 1, Policy: record.PolicyIncremental, Reason: record.PolicyReasonOperator, Approval: record.Hash{2}}}
}

// ownSnapshotRecord is a record of the snapshot barrier in A's own stream.
func ownSnapshotRecord() record.NormalRecord {
	approval := record.Hash{3}
	barrier := record.NormalRef{Stream: deliveryStream(id(2)), Sequence: 1, Creator: record.Launch{Node: id(2), Incarnation: id(99)}, Kind: record.NormalSnapshotBarrierKind, SHA256: record.Hash{1}}
	return record.NormalRecord{Creator: record.Launch{Node: id(2), Incarnation: id(99)}, Payload: record.BackupRelease{Closure: id(12), Set: id(60), Mode: record.ReleaseDiscard,
		Barrier: barrier, Released: []record.SnapshotFloor{{Stream: deliveryStream(id(2)), Floor: 1}}, Approval: &approval}}
}

// writeOwn appends r at the next sequence of the fixture's stream.
func (f *gcFixture) writeOwn(r record.NormalRecord) {
	f.t.Helper()
	f.append.Lock()
	defer f.append.Unlock()
	n := nextSeq(f.src)
	r.Stream, r.Sequence, r.Operation = deliveryStream(id(2)), n, id(byte(80+n))
	if p, ok := r.Payload.(record.BackupRelease); ok {
		p.Set = r.Operation // a snapshot record's operation is its set
		r.Payload = p
	}
	b, err := record.EncodeNormal(r)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.src.Append(context.Background(), b); err != nil {
		f.t.Fatal(err)
	}
	f.frames[n] = b
}

// The newest checkpoint of each foreign stream and the policy chain stay in
// the stream although it is archived; a newer checkpoint lets the old one go.
func TestRetentionKeepsOwnEvidence(t *testing.T) {
	for name, c := range map[string]struct {
		at2, at5 *record.NormalRecord // frames 2 and 5 of 8
		through  uint64               // what may go: whole instances of three
		at3, at6 *record.NormalRecord // the last frames of the first two instances
	}{
		"checkpoint in the last frame of an instance":       {at3: new(ownCheckpointOf(id(3), id(99), 4))},
		"replica policy in the last frame of an instance":   {at3: new(ownPolicy(id(4)))},
		"checkpoint in the last frame of the second":        {at6: new(ownCheckpointOf(id(3), id(99), 4)), through: 3},
		"replica policy in the last frame of the second":    {at6: new(ownPolicy(id(4))), through: 3},
		"refused checkpoint does not supersede a valid one": {at2: new(ownCheckpointOf(id(3), id(99), 4)), at5: new(refusedCheckpoint())},
		"refused checkpoint alone holds nothing":            {at2: new(refusedCheckpoint()), through: 6},
		"only checkpoint in the first instance":             {at2: new(ownCheckpointOf(id(3), id(99), 4))},
		"checkpoint at zero":                                {at2: new(ownCheckpointOf(id(3), id(99), 0))},
		"checkpoint in the second instance":                 {at5: new(ownCheckpointOf(id(3), id(99), 4)), through: 3},
		"superseded checkpoint":                             {at2: new(ownCheckpointOf(id(3), id(99), 4)), at5: new(ownCheckpointOf(id(3), id(99), 5)), through: 3},
		"checkpoints of two streams":                        {at2: new(ownCheckpointOf(id(3), id(99), 4)), at5: new(ownCheckpointOf(id(4), id(99), 5))},
		"decreasing checkpoint of one launch":               {at2: new(ownCheckpointOf(id(3), id(99), 4)), at5: new(ownCheckpointOf(id(3), id(99), 3))},
		"lower checkpoint of the next launch":               {at2: new(ownCheckpointOf(id(3), id(98), 4)), at5: new(ownCheckpointOf(id(3), id(99), 3)), through: 3},
		"replica policy":                                    {at2: new(ownPolicy(id(4)))},
		"first of two policies":                             {at2: new(ownPolicy(id(4))), at5: new(ownPolicy(id(3)))},
		"replica policy in the second instance":             {at5: new(ownPolicy(id(4))), through: 3},
		"snapshot record":                                   {at2: new(ownSnapshotRecord())},
		"snapshot record in the second instance":            {at5: new(ownSnapshotRecord()), through: 3},
		"policy before a snapshot record":                   {at2: new(ownPolicy(id(4))), at5: new(ownSnapshotRecord())},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newGCFixture(t, 1, 1)
			for n := uint64(2); n <= 8; n++ {
				switch {
				case n == 2 && c.at2 != nil:
					f.writeOwn(*c.at2)
				case n == 5 && c.at5 != nil:
					f.writeOwn(*c.at5)
				case n == 3 && c.at3 != nil:
					f.writeOwn(*c.at3)
				case n == 6 && c.at6 != nil:
					f.writeOwn(*c.at6)
				default:
					f.write(1)
				}
			}
			f.leases.cover = 7
			n := f.start(t)
			waitObservation(t, n, func(o DeliveryObservation) bool { return o.Converged })
			if c.through == 0 {
				o := morePasses(t, n, 4)
				f.wantIntact(name)
				if len(o.Blocked) == 0 || nextSeq(f.src) != 9 {
					t.Fatalf("%+v, next %d", o, nextSeq(f.src))
				}
				return
			}
			waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
			if o := morePasses(t, n, 3); o.Through != c.through || o.Trims != 1 || o.Err != nil {
				t.Fatalf("%+v, want through %d", o, c.through)
			}
		})
	}
}

// A checkpoint that cannot be read back fails the pass: skipping it would let
// an older one, or none, decide what may go.
func TestOwnEvidenceUnreadableCheckpoint(t *testing.T) {
	ctx := context.Background()
	if _, err := receiver.ValidateCheckpoint(refusedCheckpoint()); !errors.Is(err, receiver.ErrCheckpoint) {
		t.Fatalf("the refused checkpoint of the table is valid: %v", err)
	}
	f := newGCFixture(t, 1, 1)
	f.writeOwn(ownCheckpointOf(id(3), id(99), 4))
	frames, _ := ownFrames(t, f.src)
	if pins, err := ownEvidencePins(ctx, id(2), deliveryStream(id(2)), frames, f.src, elsewhere{}); err != nil || len(pins) != 1 {
		t.Fatalf("readable: %+v, %v", pins, err)
	}
	frames[1].Ref.SHA256[0] ^= 1
	if pins, err := ownEvidencePins(ctx, id(2), deliveryStream(id(2)), frames, f.src, elsewhere{}); err == nil {
		t.Fatalf("an unreadable checkpoint is ignored: %+v", pins)
	}
}

// The pinned checkpoint is the one a real Receiver writes and reads back.
func TestOwnEvidencePinsMatchReceiver(t *testing.T) {
	ctx := context.Background()
	disk, self := newDisk(t, id(4)), record.Launch{Node: id(4), Incarnation: id(40)}
	r := openTestReplica(t, disk, self)
	source := newGCFixture(t, 4, 4)
	s := deliveryStream(id(2))
	var pinned []uint64
	for n := uint64(1); n <= 4; n++ {
		if _, err := (testPeer{r}).Deliver(ctx, source.frames[n]); err != nil {
			t.Fatal(err)
		}
		own := openOrigin(t, disk, id(4))
		frames, bySeq := ownFrames(t, own)
		pins, err := ownEvidencePins(ctx, id(4), deliveryStream(id(4)), frames, own, elsewhere{})
		if err != nil {
			t.Fatal(err)
		}
		reply, err := r.rcv.Need(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		if len(pins) != 1 || pins[0].Category != retention.CategoryRecovery || string(bySeq[pins[0].From]) != string(reply.Checkpoint) {
			t.Fatalf("after frame %d: pins %+v are not the receiver's checkpoint", n, pins)
		}
		pinned = append(pinned, pins[0].From)
	}
	if pinned[3] <= pinned[0] {
		t.Fatalf("pins never advanced: %v", pinned)
	}
}

func ownFrames(t *testing.T, src *segment.OriginSource) (out []delivery.Frame, data map[uint64][]byte) {
	t.Helper()
	c, err := src.Cursor(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	data = map[uint64][]byte{}
	for range nextSeq(src) - 1 {
		b, ref, err := c.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		out, data[ref.Sequence] = append(out, delivery.Frame{Ref: ref, Bytes: int64(len(b))}), b
	}
	return out, data
}
