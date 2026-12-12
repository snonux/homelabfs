package delivery

import (
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Fixture: volume v placed on replicas r1, r2, r3. O is an outside origin
// (not in R); A is the sequencer, also outside R in this fixture.
var (
	volV   = uid(0x10)
	nodeO  = uid(0x20)
	nodeA  = uid(0x21)
	nodeR1 = uid(0x31)
	nodeR2 = uid(0x32)
	nodeR3 = uid(0x33)
	lifeR1 = record.Launch{Node: nodeR1, Incarnation: uid(0x41)}
	lifeR2 = record.Launch{Node: nodeR2, Incarnation: uid(0x42)}
	lifeR3 = record.Launch{Node: nodeR3, Incarnation: uid(0x43)}
	oldR2  = record.Launch{Node: nodeR2, Incarnation: uid(0x52)}
	lifeO  = record.Launch{Node: nodeO, Incarnation: uid(0x60)}
	lifeA  = record.Launch{Node: nodeA, Incarnation: uid(0x61)}
)

func uid(b byte) record.UUID {
	var u record.UUID
	u[0], u[15] = b, b
	return u
}

func stream(origin record.UUID) record.OriginStream {
	return record.OriginStream{Volume: volV, Epoch: 1, Origin: origin, Journal: uid(origin[0] + 1)}
}

func ref(s record.OriginStream, seq uint64, creator record.Launch, kind uint16) record.NormalRef {
	r := record.NormalRef{Stream: s, Sequence: seq, Creator: creator, Kind: kind}
	r.SHA256[0], r.SHA256[1], r.SHA256[2] = s.Origin[0], byte(seq), byte(kind)
	return r
}

func frame(s record.OriginStream, seq uint64, creator record.Launch, kind uint16) Frame {
	return Frame{Ref: ref(s, seq, creator, kind), Bytes: 100}
}

// prefix returns frames 1..len(kinds) of s created by creator.
func prefix(s record.OriginStream, creator record.Launch, kinds ...uint16) []Frame {
	out := make([]Frame, len(kinds))
	for i, k := range kinds {
		out[i] = frame(s, uint64(i+1), creator, k)
	}
	return out
}

// checkpoint builds r's checkpoint frame at position pos in r's own stream,
// asserting it holds s through `through` whose last ref is last.
func checkpoint(holder record.Launch, pos uint64, s record.OriginStream, through uint64, last record.NormalRef) Checkpoint {
	f := record.NormalFrontier{Stream: s, Received: through, Durable: through}
	if through > 0 {
		f.Sources = []record.SourceCoverage{{Stream: s, Holder: holder, Through: through, Last: last}}
	}
	return Checkpoint{Frame: ref(stream(holder.Node), pos, holder, record.NormalFrontierKind), Frontier: f}
}

var (
	sO = stream(nodeO)
	sA = stream(nodeA)
	// O: open, fragment, fragment, choice. A: open, grant, selection, result.
	framesO = prefix(sO, lifeO, record.NormalOpen, record.NormalFragmentKind, record.NormalFragmentKind, record.NormalChoiceKind)
	framesA = prefix(sA, lifeA, record.NormalOpen, record.NormalGrantKind, record.NormalSelectionKind, record.NormalResultKind)
)

func baseInput() Input {
	frames := append(append([]Frame{}, framesO...), framesA...)
	return Input{
		Volume:   volV,
		Replicas: []record.Launch{lifeR1, lifeR2, lifeR3},
		Frames:   frames,
	}
}

func lagFor(t *testing.T, d Derivation, r record.Launch, s record.OriginStream) Lag {
	t.Helper()
	for _, l := range d.Lag {
		if l.Replica == r && l.Stream == s {
			return l
		}
	}
	t.Fatalf("no lag entry for %x on stream origin %x", r.Node[0], s.Origin[0])
	return Lag{}
}

func obligationFor(d Derivation, r record.Launch, s record.OriginStream) (Obligation, bool) {
	for _, o := range d.Obligations {
		if o.Replica == r && o.Stream == s {
			return o, true
		}
	}
	return Obligation{}, false
}

func TestOutsideOriginFragmentsOwedToEveryReplica(t *testing.T) {
	d := derive(baseInput())
	for _, r := range []record.Launch{lifeR1, lifeR2, lifeR3} {
		for _, s := range []record.OriginStream{sO, sA} {
			o, ok := obligationFor(d, r, s)
			if !ok {
				t.Fatalf("replica %x owed nothing for origin %x", r.Node[0], s.Origin[0])
			}
			if o.Owner != s.Origin || o.From != 1 || o.Through != 4 {
				t.Fatalf("obligation = %+v, want owner %x, 1..4", o, s.Origin[0])
			}
			if l := lagFor(t, d, r, s); l.State != StateUnknown || l.FramesBehind != 4 || l.BytesBehind != 400 {
				t.Fatalf("lag = %+v, want UNKNOWN 4 frames / 400 bytes", l)
			}
		}
	}
	if len(d.Obligations) != 6 {
		t.Fatalf("obligations = %d, want 6", len(d.Obligations))
	}
}

func TestCreatorOwnsObligationNotHolder(t *testing.T) {
	in := baseInput()
	// r1 forwards a verified copy of O's frame 2: same creator bytes. The
	// duplicate is reported, the obligation stays O's.
	in.Frames = append(in.Frames, framesO[1])
	d := derive(in)
	o, ok := obligationFor(d, lifeR2, sO)
	if !ok || o.Owner != nodeO {
		t.Fatalf("obligation = %+v ok=%v, want owner O", o, ok)
	}
	want := []Duplicate{{Ref: framesO[1].Ref, Copies: 2}}
	if !reflect.DeepEqual(d.Duplicates, want) {
		t.Fatalf("duplicates = %+v, want %+v", d.Duplicates, want)
	}
}

func TestReplicaOwesNothingForItsOwnStream(t *testing.T) {
	in := baseInput()
	sR1 := stream(nodeR1)
	in.Frames = append(in.Frames, prefix(sR1, lifeR1, record.NormalOpen)...)
	d := derive(in)
	if _, ok := obligationFor(d, lifeR1, sR1); ok {
		t.Fatal("r1 owes itself its own stream")
	}
	for _, r := range []record.Launch{lifeR2, lifeR3} {
		if o, ok := obligationFor(d, r, sR1); !ok || o.Owner != nodeR1 || o.Through != 1 {
			t.Fatalf("r1 open owed to %x: %+v ok=%v", r.Node[0], o, ok)
		}
	}
}

func TestCheckpointDischargesAndClassifies(t *testing.T) {
	in := baseInput()
	in.Checkpoints = []Checkpoint{
		checkpoint(lifeR1, 2, sO, 4, framesO[3].Ref), // CURRENT
		checkpoint(lifeR2, 2, sO, 2, framesO[1].Ref), // BEHIND
		checkpoint(lifeR3, 2, sO, 0, record.NormalRef{}),
	}
	d := derive(in)
	if _, ok := obligationFor(d, lifeR1, sO); ok {
		t.Fatal("discharged obligation still listed")
	}
	if l := lagFor(t, d, lifeR1, sO); l.State != StateCurrent || l.FramesBehind != 0 || l.Through != 4 || l.Holder != lifeR1 {
		t.Fatalf("r1 lag = %+v, want CURRENT", l)
	}
	if o, _ := obligationFor(d, lifeR2, sO); o.From != 3 || o.Through != 4 {
		t.Fatalf("r2 obligation = %+v, want 3..4", o)
	}
	if l := lagFor(t, d, lifeR2, sO); l.State != StateBehind || l.FramesBehind != 2 || l.BytesBehind != 200 {
		t.Fatalf("r2 lag = %+v, want BEHIND 2", l)
	}
	if l := lagFor(t, d, lifeR3, sO); l.State != StateBehind || l.FramesBehind != 4 {
		t.Fatalf("r3 Durable=0 lag = %+v, want BEHIND 4", l)
	}
}

func TestTrailingCheckpointsAreNotOwed(t *testing.T) {
	in := baseInput()
	sR1 := stream(nodeR1)
	// r1's stream: open, then two checkpoints. Owed tail is 1.
	r1 := []Frame{frame(sR1, 1, lifeR1, record.NormalOpen),
		frame(sR1, 2, lifeR1, record.NormalFrontierKind),
		frame(sR1, 3, lifeR1, record.NormalFrontierKind)}
	in.Frames = append(in.Frames, r1...)
	in.Checkpoints = []Checkpoint{checkpoint(lifeR2, 2, sR1, 1, r1[0].Ref)}
	d := derive(in)
	l := lagFor(t, d, lifeR2, sR1)
	if l.OwedTail != 1 || l.State != StateCurrent || l.OwedTailRef == nil || *l.OwedTailRef != r1[0].Ref {
		t.Fatalf("lag = %+v, want CURRENT at owed tail 1", l)
	}
	if o, ok := obligationFor(d, lifeR3, sR1); !ok || o.Through != 1 {
		t.Fatalf("r3 obligation = %+v, want through owed tail 1", o)
	}
	// A later real frame makes the checkpoints inside the prefix owed.
	in.Frames = append(in.Frames, frame(sR1, 4, lifeR1, record.NormalFragmentKind))
	d = derive(in)
	if l := lagFor(t, d, lifeR2, sR1); l.OwedTail != 4 || l.State != StateBehind || l.FramesBehind != 3 {
		t.Fatalf("lag = %+v, want BEHIND 3 to owed tail 4", l)
	}
}

func TestRAMReceiptAndQueueNeverDischarge(t *testing.T) {
	in := baseInput()
	in.Reports = []Report{{Replica: lifeR1, Stream: sO, Received: 4}}
	d := derive(in)
	o, ok := obligationFor(d, lifeR1, sO)
	if !ok || o.From != 1 {
		t.Fatalf("RAM Received discharged: %+v ok=%v", o, ok)
	}
	if l := lagFor(t, d, lifeR1, sO); l.Received != 4 || l.State != StateUnknown || l.FramesBehind != 4 {
		t.Fatalf("lag = %+v, want UNKNOWN with Received 4 reported only", l)
	}
}

func TestRestartRederivesIdenticalObligations(t *testing.T) {
	in := baseInput()
	in.Checkpoints = []Checkpoint{
		checkpoint(lifeR1, 2, sO, 3, framesO[2].Ref),
		checkpoint(lifeR2, 2, sA, 1, framesA[0].Ref),
	}
	in.Reports = []Report{{Replica: lifeR1, Stream: sO, Received: 4}}
	before := derive(in)

	// Restart: RAM reports are gone and durable inputs arrive in another order.
	restarted := Input{Volume: in.Volume, Replicas: []record.Launch{lifeR3, lifeR1, lifeR2}}
	for i := len(in.Frames) - 1; i >= 0; i-- {
		restarted.Frames = append(restarted.Frames, in.Frames[i])
	}
	restarted.Checkpoints = []Checkpoint{in.Checkpoints[1], in.Checkpoints[0]}
	after := derive(restarted)
	if !reflect.DeepEqual(before.Obligations, after.Obligations) {
		t.Fatalf("obligations changed across restart:\n%+v\n%+v", before.Obligations, after.Obligations)
	}
	if !reflect.DeepEqual(derive(restarted), after) {
		t.Fatal("derivation not deterministic")
	}
}

func TestInventoryHoleReportedNotSkipped(t *testing.T) {
	in := baseInput()
	// O's frame 3 is missing from every durable holder in the input.
	in.Frames = append([]Frame{framesO[0], framesO[1], framesO[3]}, framesA...)
	in.Checkpoints = []Checkpoint{checkpoint(lifeR1, 2, sO, 2, framesO[1].Ref)}
	d := derive(in)
	want := []Hole{{Stream: sO, From: 3, Through: 3}}
	if !reflect.DeepEqual(d.Holes, want) {
		t.Fatalf("holes = %+v, want %+v", d.Holes, want)
	}
	l := lagFor(t, d, lifeR1, sO)
	if l.State != StateHole || l.FirstHole != 3 || l.OwedTail != 4 || l.FramesBehind != 2 {
		t.Fatalf("r1 lag = %+v, want HOLE at 3, owed tail 4", l)
	}
	if o, ok := obligationFor(d, lifeR1, sO); !ok || o.From != 3 || o.Through != 4 {
		t.Fatalf("hole skipped: %+v ok=%v", o, ok)
	}
	if l := lagFor(t, d, lifeR2, sO); l.FirstHole != 3 || l.State != StateUnknown {
		t.Fatalf("r2 lag = %+v, want UNKNOWN with first hole 3", l)
	}
}

func TestReceiverHoleReportGivesHoleState(t *testing.T) {
	in := baseInput()
	in.Checkpoints = []Checkpoint{checkpoint(lifeR1, 2, sO, 1, framesO[0].Ref)}
	in.Reports = []Report{{Replica: lifeR1, Stream: sO, Received: 1, HoleAt: 2}}
	d := derive(in)
	if l := lagFor(t, d, lifeR1, sO); l.State != StateHole || l.FirstHole != 2 {
		t.Fatalf("lag = %+v, want HOLE at 2", l)
	}
	// A hole report at or below the checkpoint is stale.
	in.Reports[0].HoleAt = 1
	if l := lagFor(t, derive(in), lifeR1, sO); l.State != StateBehind || l.FirstHole != 0 {
		t.Fatalf("stale hole report used: %+v", l)
	}
}

func TestConflictingFramesAndCheckpoints(t *testing.T) {
	in := baseInput()
	bad := framesO[1]
	bad.Ref.SHA256[9] = 0xff
	in.Frames = append(in.Frames, bad)
	d := derive(in)
	if len(d.Conflicts) != 1 || d.Conflicts[0].Stream != sO || d.Conflicts[0].Sequence != 2 || len(d.Conflicts[0].Frames) != 2 {
		t.Fatalf("conflicts = %+v", d.Conflicts)
	}
	if l := lagFor(t, d, lifeR1, sO); l.State != StateConflict {
		t.Fatalf("lag = %+v, want CONFLICT", l)
	}
	if l := lagFor(t, d, lifeR1, sA); l.State != StateUnknown {
		t.Fatalf("conflict leaked to another stream: %+v", l)
	}

	// A checkpoint whose Last differs from the creator's frame is a conflict.
	in = baseInput()
	wrong := framesO[3].Ref
	wrong.SHA256[9] = 0xee
	in.Checkpoints = []Checkpoint{checkpoint(lifeR2, 2, sO, 4, wrong)}
	d = derive(in)
	if l := lagFor(t, d, lifeR2, sO); l.State != StateConflict {
		t.Fatalf("lag = %+v, want CONFLICT", l)
	}
	if _, ok := obligationFor(d, lifeR2, sO); !ok {
		t.Fatal("mismatched checkpoint discharged")
	}
}

func TestStaleLifetimeAndLostDoNotDischarge(t *testing.T) {
	in := baseInput()
	in.Checkpoints = []Checkpoint{checkpoint(oldR2, 2, sO, 4, framesO[3].Ref)}
	d := derive(in)
	if l := lagFor(t, d, lifeR2, sO); l.State != StateUnknown || l.FramesBehind != 4 {
		t.Fatalf("old-launch checkpoint counted: %+v", l)
	}

	in.Checkpoints = []Checkpoint{checkpoint(lifeR2, 2, sO, 4, framesO[3].Ref)}
	in.Reports = []Report{{Replica: lifeR2, Stream: sO, Lost: true}}
	d = derive(in)
	if l := lagFor(t, d, lifeR2, sO); l.State != StateLost || l.FramesBehind != 4 || l.Through != 0 {
		t.Fatalf("lost lag = %+v, want LOST reopened from 1", l)
	}
	if o, ok := obligationFor(d, lifeR2, sO); !ok || o.From != 1 {
		t.Fatalf("lost obligation = %+v ok=%v, want reopened from 1", o, ok)
	}
	// A report from an older lifetime is ignored.
	in.Reports[0].Replica = oldR2
	if l := lagFor(t, derive(in), lifeR2, sO); l.State != StateCurrent {
		t.Fatalf("stale-lifetime report used: %+v", l)
	}
}

func TestInvalidCheckpointRejected(t *testing.T) {
	in := baseInput()
	c := checkpoint(lifeR1, 2, sO, 4, framesO[3].Ref)
	c.Frontier.Sources[0].Holder = lifeR2 // holder must be the frame's creator
	in.Checkpoints = []Checkpoint{c}
	d := derive(in)
	if l := lagFor(t, d, lifeR1, sO); l.State != StateUnknown {
		t.Fatalf("invalid checkpoint counted: %+v", l)
	}
	if len(d.Rejected) != 1 || d.Rejected[0].Reason == "" {
		t.Fatalf("rejected = %+v, want one", d.Rejected)
	}
	// An unverifiable checkpoint (frame at Through unknown) is rejected too.
	in.Checkpoints = []Checkpoint{checkpoint(lifeR1, 2, sO, 7, ref(sO, 7, lifeO, record.NormalFragmentKind))}
	if d := derive(in); len(d.Rejected) != 1 || lagFor(t, d, lifeR1, sO).State != StateUnknown {
		t.Fatalf("unverifiable checkpoint counted: %+v", d)
	}
	// A frame whose creator is not the stream origin is rejected.
	in.Checkpoints = nil
	in.Frames = append(in.Frames, frame(sO, 5, lifeA, record.NormalFragmentKind))
	if d := derive(in); len(d.Rejected) != 1 || lagFor(t, d, lifeR1, sO).OwedTail != 4 {
		t.Fatalf("foreign-creator frame accepted: %+v", d.Rejected)
	}
}

func TestCheckpointBlockedCause(t *testing.T) {
	in := baseInput()
	sR2 := stream(nodeR2)
	// r2's own stream has a 16-frame instance limit, so X = 2 checkpoints.
	in.Frames = append(in.Frames, frame(sR2, 1, lifeR2, record.NormalOpen),
		frame(sR2, 2, lifeR2, record.NormalFrontierKind),
		frame(sR2, 3, lifeR2, record.NormalFrontierKind))
	in.Instances = []Instance{{Stream: sR2, First: 1, Frames: 16}}
	in.Checkpoints = []Checkpoint{
		checkpoint(lifeR2, 2, sO, 4, framesO[3].Ref),
		checkpoint(lifeR2, 3, sA, 1, framesA[0].Ref),
	}
	d := derive(in)
	if l := lagFor(t, d, lifeR2, sA); l.State != StateBehind || !reflect.DeepEqual(l.Causes, []Cause{CauseCheckpointBlocked}) {
		t.Fatalf("r2/A lag = %+v, want BEHIND with CHECKPOINT_BLOCKED", l)
	}
	if l := lagFor(t, d, lifeR2, sO); l.State != StateCurrent || len(l.Causes) != 0 {
		t.Fatalf("CURRENT entry carries a cause: %+v", l)
	}
	if l := lagFor(t, d, lifeR1, sA); len(l.Causes) != 0 {
		t.Fatalf("other replica blocked: %+v", l)
	}
	// Rollover: a new instance starting after the checkpoints has a fresh budget.
	in.Instances[0].First = 4
	if l := lagFor(t, derive(in), lifeR2, sA); len(l.Causes) != 0 {
		t.Fatalf("fresh instance still blocked: %+v", l)
	}
	// The receiver may also report a refusal explicitly (byte budget).
	in.Reports = []Report{{Replica: lifeR2, Stream: sA, CheckpointBlocked: true}}
	if l := lagFor(t, derive(in), lifeR2, sA); !reflect.DeepEqual(l.Causes, []Cause{CauseCheckpointBlocked}) {
		t.Fatalf("reported block ignored: %+v", l)
	}
}

func TestCheckpointBudget(t *testing.T) {
	for _, tc := range []struct {
		frames     int
		bytes      int64
		wantFrames int
		wantBytes  int64
	}{
		{0, 0, 512, 8 << 20},
		{4096, 64 << 20, 512, 8 << 20},
		{16, 1024, 2, 128},
		{3, 7, 1, 1},
	} {
		f, b := checkpointBudget(Instance{Frames: tc.frames, Bytes: tc.bytes})
		if f != tc.wantFrames || b != tc.wantBytes {
			t.Fatalf("budget(%d,%d) = %d,%d want %d,%d", tc.frames, tc.bytes, f, b, tc.wantFrames, tc.wantBytes)
		}
	}
}

func TestWrongVolumeFrameRejected(t *testing.T) {
	in := baseInput()
	other := sO
	other.Volume = uid(0x99)
	in.Frames = append(in.Frames, frame(other, 1, lifeO, record.NormalOpen))
	d := derive(in)
	if len(d.Rejected) != 1 || len(d.Obligations) != 6 {
		t.Fatalf("wrong-volume frame: rejected=%+v obligations=%d", d.Rejected, len(d.Obligations))
	}
}

// derive adds each checkpoint's frame, and its holder stream's open frame, to
// the durable inventory, as a persisted checkpoint requires, then derives.
func derive(in Input) Derivation {
	out := in
	out.Frames = append([]Frame{}, in.Frames...)
	for _, c := range in.Checkpoints {
		out.Frames = append(out.Frames, Frame{Ref: c.Frame, Bytes: 100},
			frame(c.Frame.Stream, 1, c.Frame.Creator, record.NormalOpen))
	}
	return Derive(out)
}

func TestConflictDerivationIndependentOfOrder(t *testing.T) {
	bad := framesO[1]
	bad.Ref.SHA256[9] = 0xff
	cp := checkpoint(lifeR1, 2, sO, 2, framesO[1].Ref)
	orders := [][]Frame{
		{framesO[1], framesO[1], bad},
		{bad, framesO[1], framesO[1]},
		{framesO[1], bad, framesO[1]},
	}
	var first Derivation
	for i, conflicting := range orders {
		in := baseInput()
		in.Frames = append(append(conflicting, in.Frames...), framesO[3])
		if i%2 == 1 {
			slices.Reverse(in.Frames)
		}
		in.Checkpoints = []Checkpoint{cp}
		d := derive(in)
		if i == 0 {
			first = d
			continue
		}
		if !reflect.DeepEqual(first, d) {
			t.Fatalf("order %d changed the derivation:\n%+v\n%+v", i, first, d)
		}
	}
	l := lagFor(t, first, lifeR1, sO)
	if l.State != StateConflict || l.Through != 1 || l.Last == nil || *l.Last != framesO[0].Ref {
		t.Fatalf("lag = %+v, want CONFLICT with Through stopping at 1", l)
	}
	if o, ok := obligationFor(first, lifeR1, sO); !ok || o.From != 2 || o.Through != 4 {
		t.Fatalf("obligation = %+v ok=%v, want 2..4", o, ok)
	}
	dup := false
	for _, x := range first.Duplicates {
		if x.Ref == framesO[1].Ref {
			dup = x.Copies == 3 // two in the conflict set, one in baseInput
		}
	}
	if !dup {
		t.Fatalf("duplicates = %+v, want framesO[1] with 3 copies", first.Duplicates)
	}
}

func TestNoObligationWhenThroughReachesOwedTail(t *testing.T) {
	in := baseInput()
	in.Checkpoints = []Checkpoint{checkpoint(lifeR1, 2, sO, 4, framesO[3].Ref)}
	in.Reports = []Report{{Replica: lifeR1, Stream: sO, Conflict: true}}
	d := derive(in)
	if l := lagFor(t, d, lifeR1, sO); l.State != StateConflict || l.Through != 4 {
		t.Fatalf("lag = %+v, want CONFLICT at Through 4", l)
	}
	if o, ok := obligationFor(d, lifeR1, sO); ok {
		t.Fatalf("inverted obligation emitted: %+v", o)
	}
	for _, o := range d.Obligations {
		if o.From > o.Through {
			t.Fatalf("malformed obligation %+v", o)
		}
	}
}

func TestCheckpointMustBePersistedInHolderStream(t *testing.T) {
	in := baseInput()
	in.Checkpoints = []Checkpoint{checkpoint(lifeR1, 2, sO, 4, framesO[3].Ref)}
	d := Derive(in) // the checkpoint frame is not in the durable inventory
	if l := lagFor(t, d, lifeR1, sO); l.State != StateUnknown || len(d.Rejected) != 1 {
		t.Fatalf("unpersisted checkpoint counted: lag=%+v rejected=%+v", l, d.Rejected)
	}
	other := frame(stream(nodeR1), 2, lifeR1, record.NormalFrontierKind)
	other.Ref.SHA256[9] = 0x77 // different bytes at the checkpoint's position
	in.Frames = append(in.Frames, other)
	if d := Derive(in); lagFor(t, d, lifeR1, sO).State != StateUnknown || len(d.Rejected) != 1 {
		t.Fatalf("checkpoint with mismatched frame counted: %+v", d.Rejected)
	}
}

func TestTwoLaunchesOfOneNodeRejected(t *testing.T) {
	in := baseInput()
	in.Replicas = append(in.Replicas, oldR2)
	d := derive(in)
	for _, l := range d.Lag {
		if l.Replica.Node == nodeR2 {
			t.Fatalf("ambiguous node kept: %+v", l)
		}
	}
	if len(d.Rejected) != 2 || d.Rejected[0].Replica.Node != nodeR2 || d.Rejected[1].Replica.Node != nodeR2 {
		t.Fatalf("rejected = %+v, want both r2 launches", d.Rejected)
	}
	in.Replicas = append(in.Replicas, lifeR1) // an exact repeat is harmless
	if d := derive(in); len(d.Rejected) != 2 {
		t.Fatalf("exact repeat rejected: %+v", d.Rejected)
	}
}

func TestDecreasingDurableUnderOneLaunchRejected(t *testing.T) {
	in := baseInput()
	in.Checkpoints = []Checkpoint{
		checkpoint(lifeR1, 2, sO, 3, framesO[2].Ref),
		checkpoint(lifeR1, 3, sO, 2, framesO[1].Ref), // later and lower
	}
	d := derive(in)
	if len(d.Rejected) != 1 || d.Rejected[0].Ref != in.Checkpoints[1].Frame {
		t.Fatalf("rejected = %+v, want the decreasing checkpoint", d.Rejected)
	}
	if l := lagFor(t, d, lifeR1, sO); l.Through != 3 {
		t.Fatalf("lag = %+v, want Through 3", l)
	}
}
